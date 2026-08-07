package chunker

import (
	"fmt"
	"sort"
	"strings"

	"go-macro-review/internal/loader"
)

// Chunk 一个能塞进单次请求的素材包。
type Chunk struct {
	Index    int
	Docs     []string // 包含的文档相对路径
	Category string
	Chars    int
	Tokens   int
	Body     string
}

type Planner struct {
	budgetChars   int
	charsPerToken float64
	overlap       int
}

func NewPlanner(budgetChars int, charsPerToken float64, overlap int) *Planner {
	if charsPerToken <= 0 {
		charsPerToken = 1.6
	}
	return &Planner{budgetChars: budgetChars, charsPerToken: charsPerToken, overlap: overlap}
}

func (p *Planner) EstimateTokens(s string) int {
	return int(float64(len([]rune(s))) / p.charsPerToken)
}

// Plan 把所有文档编排成若干 chunk。
// 同类目的文档尽量放一起，模型做交叉比对时上下文更连贯。
// 单份文档超预算的，按段落切开并保留 overlap 重叠，信息不丢。
func (p *Planner) Plan(docs []loader.Doc) ([]Chunk, error) {
	if p.budgetChars <= 1000 {
		return nil, fmt.Errorf("单次可用字符预算只有 %d，太小了，请调大 context.max_tokens", p.budgetChars)
	}

	byCat := map[string][]loader.Doc{}
	var cats []string
	for _, d := range docs {
		if _, ok := byCat[d.Category]; !ok {
			cats = append(cats, d.Category)
		}
		byCat[d.Category] = append(byCat[d.Category], d)
	}
	sort.Strings(cats)

	var chunks []Chunk
	for _, cat := range cats {
		list := byCat[cat]
		sort.Slice(list, func(i, j int) bool { return list[i].Rel < list[j].Rel })

		var cur strings.Builder
		var curDocs []string
		flush := func() {
			if cur.Len() == 0 {
				return
			}
			body := cur.String()
			chunks = append(chunks, Chunk{
				Index:    len(chunks),
				Docs:     append([]string(nil), curDocs...),
				Category: cat,
				Chars:    len([]rune(body)),
				Tokens:   p.EstimateTokens(body),
				Body:     body,
			})
			cur.Reset()
			curDocs = nil
		}

		for _, d := range list {
			head := docHeader(d)
			full := head + d.Content + "\n\n"

			if len([]rune(full)) > p.budgetChars {
				flush()
				for i, part := range p.splitLong(d, head) {
					chunks = append(chunks, Chunk{
						Index:    len(chunks),
						Docs:     []string{fmt.Sprintf("%s#片段%d", d.Rel, i+1)},
						Category: cat,
						Chars:    len([]rune(part)),
						Tokens:   p.EstimateTokens(part),
						Body:     part,
					})
				}
				continue
			}

			if len([]rune(cur.String()))+len([]rune(full)) > p.budgetChars {
				flush()
			}
			cur.WriteString(full)
			curDocs = append(curDocs, d.Rel)
		}
		flush()
	}

	if len(chunks) == 0 {
		return nil, fmt.Errorf("素材目录里没有可用内容")
	}
	return chunks, nil
}

func docHeader(d loader.Doc) string {
	var sb strings.Builder
	sb.WriteString("\n===== 文档开始 =====\n")
	fmt.Fprintf(&sb, "路径: %s\n", d.Rel)
	fmt.Fprintf(&sb, "类目: %s | 格式: %s | 字符数: %d | 行数: %d\n", d.Category, d.Ext, d.Chars, d.Lines)
	if d.Note != "" {
		fmt.Fprintf(&sb, "解析备注: %s\n", d.Note)
	}
	sb.WriteString("---- 正文 ----\n")
	return sb.String()
}

// splitLong 切超长文档。优先在段落边界切，切不动再按行，
// 每片带上一片尾部 overlap 个字符，避免把一句话/一段推理拦腰砍断。
func (p *Planner) splitLong(d loader.Doc, head string) []string {
	budget := p.budgetChars - len([]rune(head)) - 200
	if budget < 500 {
		budget = 500
	}

	runes := []rune(d.Content)
	var parts []string
	start := 0
	seq := 1
	for start < len(runes) {
		end := start + budget
		if end >= len(runes) {
			end = len(runes)
		} else {
			end = backtrackBoundary(runes, start, end)
		}
		seg := string(runes[start:end])
		label := fmt.Sprintf("%s[本文档过长，已切为多片，当前第 %d 片，字符 %d-%d]\n",
			head, seq, start, end)
		parts = append(parts, label+seg+"\n\n")
		if end >= len(runes) {
			break
		}
		start = end - p.overlap
		if start < 0 || p.overlap <= 0 {
			start = end
		}
		seq++
	}
	return parts
}

// backtrackBoundary 从 end 往回找最近的段落/句子边界。
// 回溯窗口取「片段长度的 20%」和「2000 字符」里大的那个——
// 只按比例算的话，短片段的窗口小到几乎找不着边界。
// 但也不能无限往回找，否则遇到通篇没换行的大文件会退化成每次只前进一点点。
func backtrackBoundary(runes []rune, start, end int) int {
	window := (end - start) / 5
	if window < 2000 {
		window = 2000
	}
	limit := end - window
	if limit < start {
		limit = start
	}
	for i := end - 1; i > limit; i-- {
		if runes[i] == '\n' && i+1 < len(runes) && runes[i+1] == '\n' {
			return i + 1
		}
	}
	for i := end - 1; i > limit; i-- {
		if runes[i] == '\n' {
			return i + 1
		}
	}
	for i := end - 1; i > limit; i-- {
		switch runes[i] {
		case '。', '！', '？', '.', ';', '；':
			return i + 1
		}
	}
	return end
}

// Summary 给日志用的编排概览。
func Summary(chunks []Chunk) string {
	var sb strings.Builder
	total := 0
	for _, c := range chunks {
		total += c.Tokens
	}
	fmt.Fprintf(&sb, "共编排 %d 个素材包，合计约 %d token\n", len(chunks), total)
	for _, c := range chunks {
		fmt.Fprintf(&sb, "  #%d [%s] %d 字符 / 约 %d token / %d 份文档\n",
			c.Index+1, c.Category, c.Chars, c.Tokens, len(c.Docs))
	}
	return sb.String()
}
