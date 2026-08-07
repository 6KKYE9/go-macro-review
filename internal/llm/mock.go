package llm

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// mockClient 没配 API key 时用的本地引擎。
// 它不会瞎编行情观点——那样等于给你假报告。
// 它做的是真实的文本统计：抽关键词、找日期、数指标出现次数，
// 让你在不花钱的情况下确认整条流水线（加载→分块→多轮→报告→推送）是通的。
type mockClient struct {
	model     string
	round     int32 // atomic 安全自增，Map 阶段多个 goroutine 并发调 Chat
	analyzeMu sync.Mutex
}

func (m *mockClient) Name() string { return "本地模拟引擎(未配置 API key)" }

func (m *mockClient) Chat(ctx context.Context, msgs []Message) (*Response, error) {
	start := time.Now()
	seq := atomic.AddInt32(&m.round, 1)

	var input strings.Builder
	for _, msg := range msgs {
		input.WriteString(msg.Content)
		input.WriteString("\n")
	}
	text := input.String()

	// 模拟一点网络延迟，不然进度条一闪而过看不出流程
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(120 * time.Millisecond):
	}

	m.analyzeMu.Lock()
	out := m.analyze(text, int(seq))
	m.analyzeMu.Unlock()
	inTok := len([]rune(text)) * 10 / 16
	outTok := len([]rune(out)) * 10 / 16

	return &Response{
		Content: out,
		Usage: Usage{
			PromptTokens:     inTok,
			CompletionTokens: outTok,
			TotalTokens:      inTok + outTok,
		},
		Elapsed:  time.Since(start),
		Attempts: 1,
		Mocked:   true,
		RawReq:   fmt.Sprintf("[本地模拟 #%d] 输入 %d 字符 / %d 条消息", seq, len([]rune(text)), len(msgs)),
		RawResp:  fmt.Sprintf("[本地模拟 #%d] 无网络请求", seq),
	}, nil
}

var (
	reDate    = regexp.MustCompile(`\b(19|20)\d{2}[-/年]\d{1,2}([-/月]\d{1,2}日?)?`)
	rePercent = regexp.MustCompile(`-?\d+(\.\d+)?\s?%`)
	reMoney   = regexp.MustCompile(`\$\s?-?[\d,]+(\.\d+)?|-?[\d,]+(\.\d+)?\s?(美元|亿|万亿|bp|BP)`)
	reWord    = regexp.MustCompile(`[\p{Han}]{2,8}|[A-Za-z]{3,}`)
)

var indicators = []string{
	"RSI", "MACD", "EMA", "SMA", "布林", "KDJ", "资金费率", "费率",
	"美债", "收益率", "美元指数", "DXY", "加息", "降息", "缩表", "扩表",
	"CPI", "PCE", "非农", "失业率", "FOMC", "点阵图", "鲍威尔",
	"牛市", "熊市", "拐点", "回撤", "反弹", "多头", "空头", "爆仓",
	"稳定币", "USDT", "USDC", "巨鲸", "链上", "持仓", "ETF",
	"BTC", "ETH", "黄金", "现货", "合约", "杠杆",
}

func (m *mockClient) analyze(text string, seq int) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "# 本地模拟分析报告（第 %d 次调用）\n\n", seq)
	sb.WriteString("> 当前未配置模型 API key，以下内容由本地统计引擎生成。\n")
	sb.WriteString("> 它只做客观的文本计量，不产出任何行情判断——那需要真实模型。\n")
	sb.WriteString("> 在 config.yaml 里填上 model.api_key 后重跑，即可得到真实的深度复盘。\n\n")

	runes := []rune(text)
	fmt.Fprintf(&sb, "## 一、输入规模\n\n")
	fmt.Fprintf(&sb, "- 本次输入字符数：%d\n", len(runes))
	fmt.Fprintf(&sb, "- 估算 token：约 %d\n", len(runes)*10/16)
	fmt.Fprintf(&sb, "- 文本行数：%d\n\n", strings.Count(text, "\n")+1)

	fmt.Fprintf(&sb, "## 二、指标关键词命中统计\n\n")
	type kv struct {
		k string
		n int
	}
	var hits []kv
	for _, ind := range indicators {
		if n := strings.Count(text, ind); n > 0 {
			hits = append(hits, kv{ind, n})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].n != hits[j].n {
			return hits[i].n > hits[j].n
		}
		return hits[i].k < hits[j].k
	})
	if len(hits) == 0 {
		sb.WriteString("素材里没命中任何预设指标关键词，确认一下投喂的是不是财经类文档。\n\n")
	} else {
		sb.WriteString("| 指标 | 出现次数 |\n|------|----------|\n")
		for _, h := range hits {
			fmt.Fprintf(&sb, "| %s | %d |\n", h.k, h.n)
		}
		sb.WriteString("\n")
	}

	fmt.Fprintf(&sb, "## 三、时间与数值分布\n\n")
	dates := uniqSorted(reDate.FindAllString(text, -1))
	fmt.Fprintf(&sb, "- 识别到日期表述 %d 个", len(dates))
	if len(dates) > 0 {
		fmt.Fprintf(&sb, "，最早 %s，最晚 %s", dates[0], dates[len(dates)-1])
	}
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "- 识别到百分比表述 %d 处\n", len(rePercent.FindAllString(text, -1)))
	fmt.Fprintf(&sb, "- 识别到金额/点数表述 %d 处\n\n", len(reMoney.FindAllString(text, -1)))

	fmt.Fprintf(&sb, "## 四、高频词 Top 30\n\n")
	for i, w := range topWords(text, 30) {
		fmt.Fprintf(&sb, "%d. %s（%d 次）\n", i+1, w.k, w.n)
	}
	sb.WriteString("\n")

	fmt.Fprintf(&sb, "## 五、素材构成\n\n")
	for _, line := range extractDocPaths(text) {
		fmt.Fprintf(&sb, "- %s\n", line)
	}
	sb.WriteString("\n")

	sb.WriteString("## 六、说明\n\n")
	sb.WriteString("真实模型接入后，这一段会替换成：牛熊拐点逐条复盘、")
	sb.WriteString("加息降息周期与行情波动的对应关系、多维指标交叉验证结论、")
	sb.WriteString("以及基于历史规律的前瞻推演。\n")

	return sb.String()
}

type wordCount struct {
	k string
	n int
}

var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "this": true,
	"with": true, "from": true, "has": true, "was": true, "were": true,
	"are": true, "但是": true, "因为": true, "所以": true, "我们": true,
	"可以": true, "这个": true, "那个": true, "已经": true, "没有": true,
	"一个": true, "进行": true, "通过": true, "以及": true, "对于": true,
	"文档": true, "路径": true, "类目": true, "格式": true, "正文": true,
	"字符数": true, "行数": true, "开始": true, "结束": true,
}

func topWords(text string, n int) []wordCount {
	counts := map[string]int{}
	for _, w := range reWord.FindAllString(text, -1) {
		lw := strings.ToLower(w)
		if stopWords[lw] {
			continue
		}
		counts[w]++
	}
	out := make([]wordCount, 0, len(counts))
	for k, v := range counts {
		if v < 2 {
			continue
		}
		out = append(out, wordCount{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].n != out[j].n {
			return out[i].n > out[j].n
		}
		return out[i].k < out[j].k
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func extractDocPaths(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "路径: ") {
			p := strings.TrimPrefix(line, "路径: ")
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	if len(out) > 50 {
		rest := len(out) - 50
		out = out[:50]
		out = append(out, fmt.Sprintf("...另有 %d 份文档", rest))
	}
	if len(out) == 0 {
		out = append(out, "（本次输入不含文档头，可能是汇总层调用）")
	}
	return out
}
