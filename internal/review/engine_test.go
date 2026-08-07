package review

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"go-macro-review/internal/chunker"
	"go-macro-review/internal/config"
	"go-macro-review/internal/llm"
	"go-macro-review/internal/logx"
)

// fakeClient 记录每次调用收到的消息，方便断言上下文是怎么演化的。
type fakeClient struct {
	mu      sync.Mutex
	calls   [][]llm.Message
	replies []string
	failAt  int
	failErr error
	callSeq int
}

func (f *fakeClient) Name() string { return "fake" }

func (f *fakeClient) Chat(ctx context.Context, msgs []llm.Message) (*llm.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callSeq++
	seq := f.callSeq

	cp := make([]llm.Message, len(msgs))
	copy(cp, msgs)
	f.calls = append(f.calls, cp)

	if f.failAt > 0 && seq == f.failAt {
		return nil, f.failErr
	}

	reply := fmt.Sprintf("第 %d 次调用的回复", seq)
	if len(f.replies) > 0 {
		reply = f.replies[(seq-1)%len(f.replies)]
	}
	in := 0
	for _, m := range msgs {
		in += len([]rune(m.Content))
	}
	return &llm.Response{
		Content: reply,
		Usage: llm.Usage{
			PromptTokens:     in / 2,
			CompletionTokens: len([]rune(reply)) / 2,
			TotalTokens:      in/2 + len([]rune(reply))/2,
		},
		Elapsed:  time.Millisecond,
		Attempts: 1,
	}, nil
}

func testSetup(t *testing.T, rounds int) (*config.Config, *logx.Logger) {
	t.Helper()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Review.Rounds = rounds
	cfg.Model.Concurrency = 2
	cfg.Log.DumpRequest = false
	cfg.Log.DumpResponse = false

	log, err := logx.New(logx.Options{Dir: t.TempDir(), Level: "error"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	return cfg, log
}

func mkChunks(n int) []chunker.Chunk {
	out := make([]chunker.Chunk, n)
	for i := range out {
		body := fmt.Sprintf("素材包 %d 的内容", i+1)
		out[i] = chunker.Chunk{
			Index: i, Category: fmt.Sprintf("cat%d", i),
			Body: body, Chars: len([]rune(body)), Tokens: 10,
		}
	}
	return out
}

func TestRunCallsMapThenReduceThenRounds(t *testing.T) {
	cfg, log := testSetup(t, 3)
	fc := &fakeClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	res, err := e.Run(context.Background(), mkChunks(2))
	if err != nil {
		t.Fatal(err)
	}
	// 2 个精读 + 1 个汇总 + 2 个深化 = 5 次
	if len(fc.calls) != 5 {
		t.Errorf("应调用 5 次，实际 %d", len(fc.calls))
	}
	if len(res.Rounds) != 3 {
		t.Errorf("应完成 3 轮，实际 %d", len(res.Rounds))
	}
	// TotalCalls 记的是全部接口调用，含精读阶段
	if res.TotalCalls != 5 {
		t.Errorf("总调用计数应为 5（2 精读 + 3 轮次），实际 %d", res.TotalCalls)
	}
}

func TestContextAccumulatesAcrossRounds(t *testing.T) {
	// 迭代深化的前提：后一轮必须看得到前一轮的输出
	cfg, log := testSetup(t, 4)
	cfg.Context.MaxTokens = 1000000 // 给足预算，确保不触发压缩
	fc := &fakeClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	if _, err := e.Run(context.Background(), mkChunks(1)); err != nil {
		t.Fatal(err)
	}

	// 前 1 次是精读（chunks=1 时会自动跳过？这里 SkipMapPhase 默认 false 所以有）
	roundCalls := fc.calls[len(fc.calls)-3:]
	prev := 0
	for i, msgs := range roundCalls {
		if len(msgs) <= prev {
			t.Errorf("第 %d 轮消息数 %d，没比上一轮 %d 多，上下文没累加", i+2, len(msgs), prev)
		}
		prev = len(msgs)
	}

	// 最后一轮里应该能找到前面几轮的回复
	last := roundCalls[len(roundCalls)-1]
	var joined strings.Builder
	for _, m := range last {
		joined.WriteString(m.Content)
	}
	for _, want := range []string{"第 2 次调用的回复", "第 3 次调用的回复"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("最后一轮上下文里缺少 %q", want)
		}
	}
}

func TestSystemPromptAlwaysFirst(t *testing.T) {
	cfg, log := testSetup(t, 3)
	fc := &fakeClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)
	if _, err := e.Run(context.Background(), mkChunks(1)); err != nil {
		t.Fatal(err)
	}
	for i, msgs := range fc.calls {
		if len(msgs) == 0 || msgs[0].Role != "system" {
			t.Errorf("第 %d 次调用的首条消息不是 system", i+1)
		}
	}
}

func TestBudgetCompressionKicksIn(t *testing.T) {
	// 上下文超预算时必须压缩而不是崩溃
	cfg, log := testSetup(t, 4)
	cfg.Context.MaxTokens = 3000
	cfg.Context.ReserveOutput = 500
	cfg.Context.CharsPerToken = 1.0
	// 预算 = 2500 字符，让每次回复都很长，逼出压缩
	fc := &fakeClient{replies: []string{strings.Repeat("回复内容。", 300)}}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	res, err := e.Run(context.Background(), mkChunks(1))
	if err != nil {
		t.Fatalf("超预算时不该报错，应该压缩后继续: %v", err)
	}
	if len(res.Rounds) != 4 {
		t.Errorf("压缩后应该跑满 4 轮，实际 %d", len(res.Rounds))
	}

	budget := cfg.InputBudgetChars()
	for i, msgs := range fc.calls {
		total := 0
		for _, m := range msgs {
			total += len([]rune(m.Content))
		}
		// 允许一点超出（最近两轮原文是保底不压的），但不能失控
		if total > budget*3 {
			t.Errorf("第 %d 次调用输入 %d 字符，预算 %d，压缩基本没起作用", i+1, total, budget)
		}
	}
}

func TestCompressionKeepsSystemAndRecentRounds(t *testing.T) {
	cfg, log := testSetup(t, 2)
	cfg.Context.MaxTokens = 2000
	cfg.Context.ReserveOutput = 200
	cfg.Context.CharsPerToken = 1.0
	e := NewEngine(cfg, &fakeClient{}, llm.Options{}, log)

	msgs := []llm.Message{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: strings.Repeat("旧的用户消息。", 500)},
		{Role: "assistant", Content: strings.Repeat("旧的助手回复。", 500)},
		{Role: "user", Content: strings.Repeat("较近的用户消息。", 200)},
		{Role: "assistant", Content: strings.Repeat("较近的助手回复。", 200)},
		{Role: "user", Content: "最新的问题"},
	}
	out := e.fitBudget(msgs, 3)

	if out[0].Content != "系统提示" {
		t.Error("system 消息被压缩了，不该动它")
	}
	if out[len(out)-1].Content != "最新的问题" {
		t.Error("最新一条消息被改了")
	}
	if len(out) != len(msgs) {
		t.Errorf("压缩不该改变消息条数：%d vs %d", len(out), len(msgs))
	}
	// 中间那条应该被截短并留下省略标记
	if !strings.Contains(out[1].Content, "省略") {
		t.Error("早期消息没被压缩")
	}
}

func TestNoCompressionWhenWithinBudget(t *testing.T) {
	cfg, log := testSetup(t, 2)
	cfg.Context.MaxTokens = 100000
	e := NewEngine(cfg, &fakeClient{}, llm.Options{}, log)

	msgs := []llm.Message{
		{Role: "system", Content: "系统"},
		{Role: "user", Content: "短消息"},
		{Role: "assistant", Content: "短回复"},
	}
	out := e.fitBudget(msgs, 2)
	for i := range msgs {
		if out[i].Content != msgs[i].Content {
			t.Errorf("预算充足时不该改动消息 %d", i)
		}
	}
}

func TestPartialMapFailureStillProceeds(t *testing.T) {
	// 个别素材包失败不该让整次运行报废
	cfg, log := testSetup(t, 2)
	cfg.Model.Concurrency = 1 // 串行才能精确控制哪次失败
	fc := &fakeClient{failAt: 2, failErr: fmt.Errorf("模拟接口故障")}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	res, err := e.Run(context.Background(), mkChunks(3))
	if err != nil {
		t.Fatalf("部分失败不该整体报错: %v", err)
	}
	if len(res.Rounds) != 2 {
		t.Errorf("应完成 2 轮，实际 %d", len(res.Rounds))
	}
	// 失败的那批要在汇总里留下痕迹，不能假装无事发生
	found := false
	for _, m := range res.MapResults {
		if strings.Contains(m, "精读失败") {
			found = true
		}
	}
	if !found {
		t.Error("失败的素材包应在结果里标注出来")
	}
}

func TestAllMapFailureReturnsError(t *testing.T) {
	cfg, log := testSetup(t, 2)
	cfg.Model.Concurrency = 1
	cfg.Model.Retry = 0
	fc := &alwaysFailClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	if _, err := e.Run(context.Background(), mkChunks(2)); err == nil {
		t.Error("全部素材包都失败时应该报错退出")
	}
}

type alwaysFailClient struct{}

func (a *alwaysFailClient) Name() string { return "always-fail" }
func (a *alwaysFailClient) Chat(ctx context.Context, m []llm.Message) (*llm.Response, error) {
	return nil, fmt.Errorf("接口永远失败")
}

func TestRoundFailureKeepsEarlierResults(t *testing.T) {
	// 第 3 轮挂了，前两轮的成果必须保住
	cfg, log := testSetup(t, 5)
	cfg.Model.Concurrency = 1
	cfg.Review.SkipMapPhase = true
	fc := &fakeClient{failAt: 3, failErr: fmt.Errorf("第三次调用失败")}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	res, err := e.Run(context.Background(), mkChunks(1))
	if err != nil {
		t.Fatalf("中途失败应保留已有结果而不是整体报错: %v", err)
	}
	if len(res.Rounds) != 2 {
		t.Errorf("应保留前 2 轮，实际 %d 轮", len(res.Rounds))
	}
}

func TestSkipMapPhaseAvoidsExtraCalls(t *testing.T) {
	cfg, log := testSetup(t, 1)
	cfg.Review.SkipMapPhase = true
	fc := &fakeClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	if _, err := e.Run(context.Background(), mkChunks(3)); err != nil {
		t.Fatal(err)
	}
	// 跳过精读后只该有 1 次汇总调用
	if len(fc.calls) != 1 {
		t.Errorf("跳过精读后应只调 1 次，实际 %d", len(fc.calls))
	}
	// 素材原文得直接进汇总，不能丢
	var joined strings.Builder
	for _, m := range fc.calls[0] {
		joined.WriteString(m.Content)
	}
	for i := 1; i <= 3; i++ {
		if !strings.Contains(joined.String(), fmt.Sprintf("素材包 %d 的内容", i)) {
			t.Errorf("跳过精读时素材包 %d 的原文没进上下文", i)
		}
	}
}

func TestTokenAccounting(t *testing.T) {
	cfg, log := testSetup(t, 2)
	fc := &fakeClient{}
	e := NewEngine(cfg, fc, llm.Options{}, log)

	res, err := e.Run(context.Background(), mkChunks(2))
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	for _, r := range res.Rounds {
		sum += r.TotalTokens
		if r.TotalTokens == 0 {
			t.Errorf("第 %d 轮 token 计数为 0", r.Round)
		}
	}
	// 总数要包含精读阶段，所以应该大于各轮之和
	if res.TotalTokens <= sum {
		t.Errorf("总 token %d 应大于各轮之和 %d（还有精读阶段的消耗）", res.TotalTokens, sum)
	}
}

func TestContextCancellation(t *testing.T) {
	cfg, log := testSetup(t, 5)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立刻取消

	e := NewEngine(cfg, &slowClient{}, llm.Options{}, log)
	_, err := e.Run(ctx, mkChunks(1))
	if err == nil {
		t.Error("上下文取消后应该中止")
	}
}

type slowClient struct{}

func (s *slowClient) Name() string { return "slow" }
func (s *slowClient) Chat(ctx context.Context, m []llm.Message) (*llm.Response, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		return &llm.Response{Content: "慢回复"}, nil
	}
}

func TestRoundPromptsDiffer(t *testing.T) {
	// 每轮换角度，否则模型只会把上轮的话换个说法
	seen := map[string]bool{}
	for r := 2; r <= 5; r++ {
		p := buildRoundPrompt(r, []string{"RSI"}, 3, 1000, "")
		if seen[p] {
			t.Errorf("第 %d 轮提示词和之前某轮重复了", r)
		}
		seen[p] = true
	}
}

func TestPromptsContainIndicators(t *testing.T) {
	inds := []string{"RSI", "MACD", "资金费率"}
	p := buildMapPrompt(chunkInfo{Category: "test", Body: "素材"}, inds, 3)
	for _, ind := range inds {
		if !strings.Contains(p, ind) {
			t.Errorf("精读提示词里缺少指标 %s", ind)
		}
	}
	r := buildReducePrompt([]string{"结果"}, inds, 3, 10000)
	for _, ind := range inds {
		if !strings.Contains(r, ind) {
			t.Errorf("汇总提示词里缺少指标 %s", ind)
		}
	}
}

func TestMapPromptCarriesFullBody(t *testing.T) {
	body := "这是完整的素材正文，一个字都不能少。数字 12345。"
	p := buildMapPrompt(chunkInfo{Category: "c", Body: body}, []string{"RSI"}, 3)
	if !strings.Contains(p, body) {
		t.Error("素材正文没有完整进入提示词")
	}
}

func TestBuildRoundPromptWithCustomTheme(t *testing.T) {
	p := buildRoundPrompt(2, []string{"RSI"}, 3, 1000, "流动性分析")
	if !strings.Contains(p, "流动性分析") {
		t.Error("自定义主题没有出现在提示词里")
	}
	// 自定义主题时不该出现默认的硬编码内容
	if strings.Contains(p, "数据校验与结论证伪") {
		t.Error("传了自定义主题，不应该还出现默认主题文字")
	}
}

func TestBuildRoundPromptCustomVsDefault(t *testing.T) {
	def := buildRoundPrompt(2, []string{"RSI"}, 3, 1000, "")
	cust := buildRoundPrompt(2, []string{"RSI"}, 3, 1000, "自定义角度")
	if def == cust {
		t.Error("传空字符串和传自定义主题的提示词不该一样")
	}
	empty := buildRoundPrompt(2, []string{"RSI"}, 3, 1000, "")
	if empty != def {
		t.Error("空字符串应走默认主题路径")
	}
}

func TestRoundThemeMethod(t *testing.T) {
	cfg, _ := config.Load("")
	cfg.Review.RoundThemes = []string{"自定义A", "自定义B"}
	e := &Engine{cfg: cfg}
	if got := e.roundTheme(2); got != "自定义A" {
		t.Errorf("第2轮主题应为自定义A，实际 %q", got)
	}
	if got := e.roundTheme(3); got != "自定义B" {
		t.Errorf("第3轮主题应为自定义B，实际 %q", got)
	}
	// 超出 themes 长度应回退到默认
	if got := e.roundTheme(5); got == "自定义A" || got == "自定义B" {
		t.Errorf("第5轮没有对应主题，应回退默认，实际 %q", got)
	}
	// 空白字符串也回退默认
	cfg.Review.RoundThemes = []string{"", "  "}
	if got := e.roundTheme(2); got == "" || got == " " {
		t.Errorf("空白主题应回退默认")
	}
}
