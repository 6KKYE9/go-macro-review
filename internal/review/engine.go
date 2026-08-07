package review

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"go-macro-review/internal/chunker"
	"go-macro-review/internal/config"
	"go-macro-review/internal/llm"
	"go-macro-review/internal/logx"
)

type chunkInfo struct {
	Index    int
	Category string
	Body     string
}

// RoundResult 一轮推理的结果与账单。
type RoundResult struct {
	Round        int
	Title        string
	Content      string
	PromptTokens int
	OutputTokens int
	TotalTokens  int
	Elapsed      time.Duration
	Calls        int
	Mocked       bool
}

type Result struct {
	Rounds      []RoundResult
	MapResults  []string
	TotalTokens int
	TotalCalls  int
	Elapsed     time.Duration
	InputChars  int
	ChunkCount  int
	Mocked      bool
}

type Engine struct {
	cfg        *config.Config
	client     llm.Client
	clientOpts llm.Options
	log        *logx.Logger
}

func NewEngine(cfg *config.Config, client llm.Client, opts llm.Options, log *logx.Logger) *Engine {
	return &Engine{cfg: cfg, client: client, clientOpts: opts, log: log}
}

// Run 完整流程：Map 分批精读 → Reduce 汇总 → 多轮深化。
func (e *Engine) Run(ctx context.Context, chunks []chunker.Chunk) (*Result, error) {
	start := time.Now()
	res := &Result{ChunkCount: len(chunks)}
	for _, c := range chunks {
		res.InputChars += c.Chars
	}

	e.log.Section("阶段一：分批精读（Map）")
	mapOut, mapTokens, mapCalls, err := e.runMap(ctx, chunks)
	if err != nil {
		return nil, err
	}
	res.MapResults = mapOut
	res.TotalTokens += mapTokens
	res.TotalCalls += mapCalls
	e.log.Infof("分批精读完成：%d 个素材包，累计 %d token", len(chunks), mapTokens)

	// 多轮推理共用一条消息链。每轮把上一轮输出留在上下文里，
	// 这样第 N 轮能看到前面所有内容——这是"迭代深化"的关键。
	// 但上下文会持续膨胀，所以每轮开始前先做一次预算检查。
	history := []llm.Message{{Role: "system", Content: systemPrompt}}

	e.log.Section("阶段二：全局复盘（Reduce · 第 1 轮）")
	reducePrompt := buildReducePrompt(mapOut, e.cfg.Review.Indicators,
		e.cfg.Review.FocusYears, e.cfg.Review.MinWordsCN)
	history = append(history, llm.Message{Role: "user", Content: reducePrompt})

	r1, err := e.call(ctx, history, "第1轮_全局复盘")
	if err != nil {
		return nil, fmt.Errorf("第 1 轮复盘失败: %w", err)
	}
	history = append(history, llm.Message{Role: "assistant", Content: r1.Content})
	res.Rounds = append(res.Rounds, RoundResult{
		Round: 1, Title: "全局复盘", Content: r1.Content,
		PromptTokens: r1.Usage.PromptTokens, OutputTokens: r1.Usage.CompletionTokens,
		TotalTokens: r1.Usage.TotalTokens, Elapsed: r1.Elapsed, Calls: 1, Mocked: r1.Mocked,
	})
	res.TotalTokens += r1.Usage.TotalTokens
	res.TotalCalls++
	res.Mocked = r1.Mocked
	e.logRound(1, r1)

	for round := 2; round <= e.cfg.Review.Rounds; round++ {
		theme := e.roundTheme(round)
		e.log.Section(fmt.Sprintf("阶段二：深度推演 · 第 %d 轮 · %s", round, theme))

		prompt := buildRoundPrompt(round, e.cfg.Review.Indicators,
			e.cfg.Review.FocusYears, e.cfg.Review.MinWordsCN, theme)
		candidate := append(history, llm.Message{Role: "user", Content: prompt})

		// 累加式上下文迟早会撑爆窗口。撑不下时把最早的轮次压成摘要，
		// 保留 system 和最近两轮原文——直接报错退出等于前面几轮白跑了。
		candidate = e.fitBudget(candidate, round)

		cl := e.client
		if e.cfg.Review.TemperatureDecay > 0 && !e.cfg.MockMode() {
			t := e.cfg.Model.Temperature * (1 - e.cfg.Review.TemperatureDecay*float64(round-1))
			if t < 0.1 {
				t = 0.1
			}
			cl = llm.New(e.clientOpts.WithTemp(t))
			e.log.Debugf("第 %d 轮温度：%.3f → %.3f", round, e.cfg.Model.Temperature, t)
		}
		r, err := e.callWith(ctx, cl, candidate, fmt.Sprintf("第%d轮_深度推演", round))
		if err != nil {
			e.log.Errorf("第 %d 轮失败，保留已完成的 %d 轮结果: %v", round, len(res.Rounds), err)
			break
		}
		history = append(candidate, llm.Message{Role: "assistant", Content: r.Content})
		res.Rounds = append(res.Rounds, RoundResult{
			Round: round, Title: theme, Content: r.Content,
			PromptTokens: r.Usage.PromptTokens, OutputTokens: r.Usage.CompletionTokens,
			TotalTokens: r.Usage.TotalTokens, Elapsed: r.Elapsed, Calls: 1, Mocked: r.Mocked,
		})
		res.TotalTokens += r.Usage.TotalTokens
		res.TotalCalls++
		e.logRound(round, r)
	}

	res.Elapsed = time.Since(start)
	return res, nil
}

func roundTitle(r int) string {
	switch r {
	case 2:
		return "数据校验与结论证伪"
	case 3:
		return "跨市场传导机制"
	case 4:
		return "量化规律提炼"
	default:
		return "综合结论与前瞻框架"
	}
}

// roundTheme 从配置里取本轮主题，没配就用默认。
func (e *Engine) roundTheme(round int) string {
	idx := round - 2 // 第 2 轮对应 themes[0]
	themes := e.cfg.Review.RoundThemes
	if idx >= 0 && idx < len(themes) && strings.TrimSpace(themes[idx]) != "" {
		return strings.TrimSpace(themes[idx])
	}
	return roundTitle(round)
}

func (e *Engine) runMap(ctx context.Context, chunks []chunker.Chunk) ([]string, int, int, error) {
	if e.cfg.Review.SkipMapPhase {
		// 素材本来就少、一个包就装得下时，精读阶段是多余的一次调用
		out := make([]string, len(chunks))
		for i, c := range chunks {
			out[i] = c.Body
		}
		e.log.Infof("已跳过分批精读阶段（skip_map_phase=true），素材原文直接进入汇总")
		return out, 0, 0, nil
	}

	results := make([]string, len(chunks))
	errs := make([]error, len(chunks))
	var totalTokens int
	var calls int
	var mu sync.Mutex

	sem := make(chan struct{}, e.cfg.Model.Concurrency)
	var wg sync.WaitGroup

	for i, c := range chunks {
		wg.Add(1)
		go func(i int, c chunker.Chunk) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			msgs := []llm.Message{
				{Role: "system", Content: systemPrompt},
				{Role: "user", Content: buildMapPrompt(chunkInfo{
					Index: c.Index, Category: c.Category, Body: c.Body,
				}, e.cfg.Review.Indicators, e.cfg.Review.FocusYears)},
			}
			tag := fmt.Sprintf("精读_包%02d_%s", c.Index+1, c.Category)
			r, err := e.call(ctx, msgs, tag)
			if err != nil {
				errs[i] = err
				return
			}
			mu.Lock()
			results[i] = r.Content
			totalTokens += r.Usage.TotalTokens
			calls++
			mu.Unlock()
			e.log.Infof("素材包 %d/%d [%s] 精读完成，%d token，耗时 %s",
				c.Index+1, len(chunks), c.Category, r.Usage.TotalTokens, r.Elapsed.Truncate(time.Millisecond))
		}(i, c)
	}
	wg.Wait()

	// 个别包失败不影响整体，但全挂了就没必要往下走
	var okCount int
	var firstErr error
	for i := range results {
		if errs[i] != nil {
			e.log.Warnf("素材包 %d 精读失败: %v", i+1, errs[i])
			if firstErr == nil {
				firstErr = errs[i]
			}
			results[i] = fmt.Sprintf("[第 %d 批素材精读失败，本批内容未纳入分析：%v]", i+1, errs[i])
			continue
		}
		okCount++
	}
	if okCount == 0 {
		return nil, 0, 0, fmt.Errorf("所有素材包都精读失败，首个错误: %w", firstErr)
	}
	if okCount < len(results) {
		e.log.Warnf("有 %d/%d 个素材包失败，将带着缺口继续汇总", len(results)-okCount, len(results))
	}
	return results, totalTokens, calls, nil
}

// fitBudget 上下文超预算时做压缩。
// 策略：保 system、保最近两轮原文，更早的轮次截成摘要。
func (e *Engine) fitBudget(msgs []llm.Message, round int) []llm.Message {
	budget := e.cfg.InputBudgetChars()
	total := 0
	for _, m := range msgs {
		total += len([]rune(m.Content))
	}
	if total <= budget {
		e.log.Debugf("第 %d 轮上下文 %d 字符，预算 %d，无需压缩", round, total, budget)
		return msgs
	}

	e.log.Warnf("第 %d 轮上下文 %d 字符已超预算 %d，开始压缩早期轮次", round, total, budget)

	keepTail := 4 // 最近两轮的 user+assistant
	if len(msgs) <= keepTail+1 {
		return msgs
	}

	out := []llm.Message{msgs[0]}
	middle := msgs[1 : len(msgs)-keepTail]
	tail := msgs[len(msgs)-keepTail:]

	tailChars := 0
	for _, m := range tail {
		tailChars += len([]rune(m.Content))
	}
	remain := budget - tailChars - len([]rune(msgs[0].Content))
	if remain < 2000 {
		remain = 2000
	}
	per := remain / maxInt(len(middle), 1)

	for _, m := range middle {
		r := []rune(m.Content)
		if len(r) <= per {
			out = append(out, m)
			continue
		}
		// 掐头去尾各留一半，中间省略。结论通常在开头和结尾
		half := per / 2
		compressed := string(r[:half]) +
			fmt.Sprintf("\n\n...[此处省略 %d 字，为控制上下文长度所做的压缩]...\n\n", len(r)-per) +
			string(r[len(r)-half:])
		out = append(out, llm.Message{Role: m.Role, Content: compressed})
	}
	out = append(out, tail...)

	after := 0
	for _, m := range out {
		after += len([]rune(m.Content))
	}
	e.log.Infof("压缩完成：%d → %d 字符", total, after)
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (e *Engine) call(ctx context.Context, msgs []llm.Message, tag string) (*llm.Response, error) {
	return e.callWith(ctx, e.client, msgs, tag)
}

func (e *Engine) callWith(ctx context.Context, cl llm.Client, msgs []llm.Message, tag string) (*llm.Response, error) {
	inChars := 0
	for _, m := range msgs {
		inChars += len([]rune(m.Content))
	}
	e.log.Debugf("[%s] 发起请求：%d 条消息，%d 字符", tag, len(msgs), inChars)

	if e.cfg.Log.DumpRequest {
		var sb strings.Builder
		fmt.Fprintf(&sb, "=== 请求 %s ===\n模型: %s\n消息数: %d\n输入字符: %d\n\n",
			tag, cl.Name(), len(msgs), inChars)
		for i, m := range msgs {
			fmt.Fprintf(&sb, "----- [%d] role=%s (%d 字符) -----\n%s\n\n",
				i+1, m.Role, len([]rune(m.Content)), m.Content)
		}
		if p := e.log.Dump("req_"+tag, sb.String()); p != "" {
			e.log.Debugf("[%s] 完整请求报文已存: %s", tag, p)
		}
	}

	r, err := cl.Chat(ctx, msgs)
	if err != nil {
		return nil, err
	}

	if e.cfg.Log.DumpResponse {
		var sb strings.Builder
		fmt.Fprintf(&sb, "=== 响应 %s ===\n耗时: %s\n尝试次数: %d\n输入token: %d\n输出token: %d\n合计: %d\n\n----- 正文 -----\n%s\n",
			tag, r.Elapsed, r.Attempts, r.Usage.PromptTokens,
			r.Usage.CompletionTokens, r.Usage.TotalTokens, r.Content)
		if p := e.log.Dump("resp_"+tag, sb.String()); p != "" {
			e.log.Debugf("[%s] 完整响应已存: %s", tag, p)
		}
	}
	return r, nil
}

func (e *Engine) logRound(round int, r *llm.Response) {
	e.log.Infof("第 %d 轮完成 | 输入 %d token | 输出 %d token | 合计 %d token | 耗时 %s | 正文 %d 字",
		round, r.Usage.PromptTokens, r.Usage.CompletionTokens, r.Usage.TotalTokens,
		r.Elapsed.Truncate(time.Millisecond), len([]rune(r.Content)))
}
