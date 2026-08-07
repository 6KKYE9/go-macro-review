package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go-macro-review/internal/chunker"
	"go-macro-review/internal/loader"
	"go-macro-review/internal/review"
)

type Meta struct {
	ProjectName string
	Model       string
	StartedAt   time.Time
	Stats       *loader.Stats
	Chunks      []chunker.Chunk
	Result      *review.Result
}

// Write 按配置格式输出报告。format: markdown / json / html / all。
func Write(dir string, m Meta, format string) ([]string, error) {
	stamp := m.StartedAt.Format("20060102_150405")
	outDir := filepath.Join(dir, stamp)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	var written []string

	switch format {
	case "markdown":
		ws, err := writeMarkdown(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
	case "json":
		ws, err := writeJSON(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
	case "html":
		ws, err := writeHTML(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
	case "all":
		ws, err := writeMarkdown(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
		ws, err = writeJSON(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
		ws, err = writeHTML(outDir, m)
		if err != nil {
			return nil, err
		}
		written = append(written, ws...)
	default:
		return nil, fmt.Errorf("不支持的报告格式: %q", format)
	}

	return written, nil
}

func writeMarkdown(outDir string, m Meta) ([]string, error) {
	var written []string

	main := filepath.Join(outDir, "复盘报告.md")
	if err := os.WriteFile(main, []byte(buildMain(m)), 0o644); err != nil {
		return nil, err
	}
	written = append(written, main)

	for _, r := range m.Result.Rounds {
		p := filepath.Join(outDir, fmt.Sprintf("第%d轮_%s.md", r.Round, safeName(r.Title)))
		content := fmt.Sprintf("# 第 %d 轮：%s\n\n"+
			"- 输入 token：%d\n- 输出 token：%d\n- 合计：%d\n- 耗时：%s\n- 正文字数：%d\n\n---\n\n%s\n",
			r.Round, r.Title, r.PromptTokens, r.OutputTokens, r.TotalTokens,
			r.Elapsed.Truncate(time.Millisecond), len([]rune(r.Content)), r.Content)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return nil, err
		}
		written = append(written, p)
	}

	if len(m.Result.MapResults) > 0 {
		p := filepath.Join(outDir, "分批精读明细.md")
		var sb strings.Builder
		sb.WriteString("# 分批精读明细\n\n")
		for i, r := range m.Result.MapResults {
			cat := ""
			if i < len(m.Chunks) {
				cat = m.Chunks[i].Category
			}
			fmt.Fprintf(&sb, "\n## 第 %d 批 [%s]\n\n%s\n\n---\n", i+1, cat, r)
		}
		if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
			return nil, err
		}
		written = append(written, p)
	}

	ledger := filepath.Join(outDir, "运行台账.md")
	if err := os.WriteFile(ledger, []byte(buildLedger(m)), 0o644); err != nil {
		return nil, err
	}
	written = append(written, ledger)

	return written, nil
}

func writeJSON(outDir string, m Meta) ([]string, error) {
	type jsonRound struct {
		Round        int    `json:"round"`
		Title        string `json:"title"`
		Content      string `json:"content"`
		PromptTokens int    `json:"prompt_tokens"`
		OutputTokens int    `json:"output_tokens"`
		TotalTokens  int    `json:"total_tokens"`
		ElapsedMs    int64  `json:"elapsed_ms"`
		CharCount    int    `json:"char_count"`
	}
	type jsonChunk struct {
		Index    int      `json:"index"`
		Category string   `json:"category"`
		Chars    int      `json:"chars"`
		Tokens   int      `json:"tokens"`
		Docs     []string `json:"docs"`
	}
	type jsonOutput struct {
		Project     string         `json:"project"`
		Model       string         `json:"model"`
		Mocked      bool           `json:"mocked"`
		StartedAt   string         `json:"started_at"`
		TotalFiles  int            `json:"total_files"`
		TotalChars  int            `json:"total_chars"`
		TotalBytes  int64          `json:"total_bytes"`
		ChunkCount  int            `json:"chunk_count"`
		TotalCalls  int            `json:"total_calls"`
		TotalTokens int            `json:"total_tokens"`
		ElapsedMs   int64          `json:"elapsed_ms"`
		Rounds      []jsonRound    `json:"rounds"`
		MapResults  []string       `json:"map_results,omitempty"`
		Chunks      []jsonChunk    `json:"chunks"`
		Skipped     []string       `json:"skipped,omitempty"`
		ByCategory  map[string]int `json:"by_category"`
	}

	out := jsonOutput{
		Project:     m.ProjectName,
		Model:       m.Model,
		Mocked:      m.Result.Mocked,
		StartedAt:   m.StartedAt.Format(time.RFC3339),
		TotalFiles:  m.Stats.Files,
		TotalChars:  m.Stats.TotalChars,
		TotalBytes:  m.Stats.TotalBytes,
		ChunkCount:  m.Result.ChunkCount,
		TotalCalls:  m.Result.TotalCalls,
		TotalTokens: m.Result.TotalTokens,
		ElapsedMs:   m.Result.Elapsed.Milliseconds(),
		MapResults:  m.Result.MapResults,
		Skipped:     m.Stats.Skipped,
		ByCategory:  m.Stats.ByCategory,
	}
	for _, r := range m.Result.Rounds {
		out.Rounds = append(out.Rounds, jsonRound{
			Round: r.Round, Title: r.Title, Content: r.Content,
			PromptTokens: r.PromptTokens, OutputTokens: r.OutputTokens,
			TotalTokens: r.TotalTokens, ElapsedMs: r.Elapsed.Milliseconds(),
			CharCount: len([]rune(r.Content)),
		})
	}
	for _, c := range m.Chunks {
		out.Chunks = append(out.Chunks, jsonChunk{
			Index: c.Index, Category: c.Category,
			Chars: c.Chars, Tokens: c.Tokens, Docs: c.Docs,
		})
	}

	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	p := filepath.Join(outDir, "复盘报告.json")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		return nil, err
	}
	return []string{p}, nil
}

func writeHTML(outDir string, m Meta) ([]string, error) {
	r := m.Result
	var sb strings.Builder

	sb.WriteString(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>`)
	sb.WriteString(m.ProjectName)
	sb.WriteString(` 复盘报告</title>
<style>
  body{font-family:"Microsoft YaHei","PingFang SC",sans-serif;max-width:900px;margin:0 auto;padding:20px;color:#222;background:#fafafa}
  h1{color:#1a1a2e;border-bottom:3px solid #e94560;padding-bottom:8px}
  h2{color:#16213e;border-bottom:1px solid #ddd;padding-bottom:4px;margin-top:40px}
  h3{color:#0f3460}
  table{border-collapse:collapse;width:100%;margin:12px 0}
  th,td{border:1px solid #ddd;padding:6px 10px;text-align:left}
  th{background:#16213e;color:#fff}
  tr:nth-child(even){background:#f2f2f2}
  .warn{background:#fff3cd;border-left:4px solid #ffc107;padding:10px 16px;margin:10px 0}
  .meta{color:#666;font-size:14px}
  hr{margin:30px 0;border:none;border-top:1px solid #ccc}
  .round-content{white-space:pre-wrap;line-height:1.8}
</style>
</head>
<body>
`)

	fmt.Fprintf(&sb, "<h1>%s 复盘报告</h1>\n", m.ProjectName)
	fmt.Fprintf(&sb, "<p class=\"meta\">生成时间：%s</p>\n", m.StartedAt.Format("2006-01-02 15:04:05"))

	if r.Mocked {
		sb.WriteString(`<div class="warn">
<strong>注意</strong>：本次运行未配置模型 API key，内容由本地统计引擎生成，只有客观计量数据，没有行情判断。填上 key 重跑可得到真实复盘。
</div>
`)
	}

	sb.WriteString("<h2>本次运行概览</h2>\n")
	sb.WriteString("<table><tr><th>项目</th><th>数值</th></tr>\n")
	fmt.Fprintf(&sb, "<tr><td>素材文件数</td><td>%d</td></tr>\n", m.Stats.Files)
	fmt.Fprintf(&sb, "<tr><td>素材总字符数</td><td>%s</td></tr>\n", comma(m.Stats.TotalChars))
	fmt.Fprintf(&sb, "<tr><td>素材总体积</td><td>%s</td></tr>\n", humanBytes(m.Stats.TotalBytes))
	fmt.Fprintf(&sb, "<tr><td>编排素材包</td><td>%d 个</td></tr>\n", r.ChunkCount)
	fmt.Fprintf(&sb, "<tr><td>模型</td><td>%s</td></tr>\n", m.Model)
	fmt.Fprintf(&sb, "<tr><td>接口调用次数</td><td>%d</td></tr>\n", r.TotalCalls)
	fmt.Fprintf(&sb, "<tr><td>累计 token</td><td>%s</td></tr>\n", comma(r.TotalTokens))
	fmt.Fprintf(&sb, "<tr><td>完成轮次</td><td>%d</td></tr>\n", len(r.Rounds))
	fmt.Fprintf(&sb, "<tr><td>总耗时</td><td>%s</td></tr>\n</table>\n", r.Elapsed.Truncate(time.Second))

	sb.WriteString("<h2>各轮 token 消耗</h2>\n")
	sb.WriteString("<table><tr><th>轮次</th><th>主题</th><th>输入</th><th>输出</th><th>合计</th><th>耗时</th><th>字数</th></tr>\n")
	for _, rd := range r.Rounds {
		fmt.Fprintf(&sb, "<tr><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%d</td></tr>\n",
			rd.Round, rd.Title, comma(rd.PromptTokens), comma(rd.OutputTokens),
			comma(rd.TotalTokens), rd.Elapsed.Truncate(time.Millisecond), len([]rune(rd.Content)))
	}
	fmt.Fprintf(&sb, "</table>\n<p><strong>累计 token（含分批精读）：%s</strong></p>\n", comma(r.TotalTokens))

	sb.WriteString("<h2>素材构成</h2>\n")
	sb.WriteString("<table><tr><th>类目</th><th>文件数</th></tr>\n")
	var cats []string
	for c := range m.Stats.ByCategory {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		fmt.Fprintf(&sb, "<tr><td>%s</td><td>%d</td></tr>\n", c, m.Stats.ByCategory[c])
	}
	sb.WriteString("</table>\n")

	sb.WriteString("<hr>\n")
	for _, rd := range r.Rounds {
		fmt.Fprintf(&sb, "<h2>第 %d 轮：%s</h2>\n", rd.Round, rd.Title)
		sb.WriteString("<div class=\"round-content\">\n")
		sb.WriteString(htmlEscape(rd.Content))
		sb.WriteString("</div>\n<hr>\n")
	}

	sb.WriteString("</body></html>\n")

	p := filepath.Join(outDir, "复盘报告.html")
	if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
		return nil, err
	}
	return []string{p}, nil
}

func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "\n", "<br>\n")
	return s
}

func safeName(s string) string {
	s = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_",
		"?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(s)
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

func buildMain(m Meta) string {
	var sb strings.Builder
	r := m.Result

	fmt.Fprintf(&sb, "# %s 复盘报告\n\n", m.ProjectName)
	fmt.Fprintf(&sb, "生成时间：%s\n\n", m.StartedAt.Format("2006-01-02 15:04:05"))

	if r.Mocked {
		sb.WriteString("> **注意**：本次运行未配置模型 API key，内容由本地统计引擎生成，\n")
		sb.WriteString("> 只有客观计量数据，没有行情判断。填上 key 重跑可得到真实复盘。\n\n")
	}

	sb.WriteString("## 本次运行概览\n\n")
	sb.WriteString("| 项目 | 数值 |\n|------|------|\n")
	fmt.Fprintf(&sb, "| 素材文件数 | %d |\n", m.Stats.Files)
	fmt.Fprintf(&sb, "| 素材总字符数 | %s |\n", comma(m.Stats.TotalChars))
	fmt.Fprintf(&sb, "| 素材总体积 | %s |\n", humanBytes(m.Stats.TotalBytes))
	fmt.Fprintf(&sb, "| 编排素材包 | %d 个 |\n", r.ChunkCount)
	fmt.Fprintf(&sb, "| 模型 | %s |\n", m.Model)
	fmt.Fprintf(&sb, "| 接口调用次数 | %d |\n", r.TotalCalls)
	fmt.Fprintf(&sb, "| 累计 token | %s |\n", comma(r.TotalTokens))
	fmt.Fprintf(&sb, "| 完成轮次 | %d |\n", len(r.Rounds))
	fmt.Fprintf(&sb, "| 总耗时 | %s |\n\n", r.Elapsed.Truncate(time.Second))

	sb.WriteString("## 素材构成\n\n")
	sb.WriteString("| 类目 | 文件数 |\n|------|--------|\n")
	var cats []string
	for c := range m.Stats.ByCategory {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		fmt.Fprintf(&sb, "| %s | %d |\n", c, m.Stats.ByCategory[c])
	}
	sb.WriteString("\n")

	if len(m.Stats.Skipped) > 0 {
		fmt.Fprintf(&sb, "### 跳过的文件（%d 个）\n\n", len(m.Stats.Skipped))
		limit := len(m.Stats.Skipped)
		if limit > 30 {
			limit = 30
		}
		for _, s := range m.Stats.Skipped[:limit] {
			fmt.Fprintf(&sb, "- %s\n", s)
		}
		if len(m.Stats.Skipped) > 30 {
			fmt.Fprintf(&sb, "- ...另有 %d 个\n", len(m.Stats.Skipped)-30)
		}
		sb.WriteString("\n")
	}

	sb.WriteString("---\n\n")
	for _, rd := range r.Rounds {
		fmt.Fprintf(&sb, "# 第 %d 轮：%s\n\n", rd.Round, rd.Title)
		sb.WriteString(rd.Content)
		sb.WriteString("\n\n---\n\n")
	}
	return sb.String()
}

func buildLedger(m Meta) string {
	var sb strings.Builder
	r := m.Result

	sb.WriteString("# 运行台账\n\n")
	fmt.Fprintf(&sb, "开始时间：%s\n总耗时：%s\n\n",
		m.StartedAt.Format("2006-01-02 15:04:05"), r.Elapsed.Truncate(time.Millisecond))

	sb.WriteString("## 各轮 token 消耗\n\n")
	sb.WriteString("| 轮次 | 主题 | 输入 | 输出 | 合计 | 耗时 | 字数 |\n")
	sb.WriteString("|------|------|------|------|------|------|------|\n")
	for _, rd := range r.Rounds {
		fmt.Fprintf(&sb, "| %d | %s | %s | %s | %s | %s | %d |\n",
			rd.Round, rd.Title, comma(rd.PromptTokens), comma(rd.OutputTokens),
			comma(rd.TotalTokens), rd.Elapsed.Truncate(time.Millisecond), len([]rune(rd.Content)))
	}
	fmt.Fprintf(&sb, "\n**累计 token（含分批精读）：%s**\n\n", comma(r.TotalTokens))

	sb.WriteString("## 素材包编排\n\n")
	sb.WriteString("| 序号 | 类目 | 字符数 | 估算 token | 文档数 |\n")
	sb.WriteString("|------|------|--------|------------|--------|\n")
	for _, c := range m.Chunks {
		fmt.Fprintf(&sb, "| %d | %s | %s | %s | %d |\n",
			c.Index+1, c.Category, comma(c.Chars), comma(c.Tokens), len(c.Docs))
	}
	sb.WriteString("\n## 每个素材包包含的文档\n\n")
	for _, c := range m.Chunks {
		fmt.Fprintf(&sb, "### 包 %d [%s]\n\n", c.Index+1, c.Category)
		for _, d := range c.Docs {
			fmt.Fprintf(&sb, "- %s\n", d)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func comma(n int) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	out = append([]string{s}, out...)
	res := strings.Join(out, ",")
	if neg {
		return "-" + res
	}
	return res
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
