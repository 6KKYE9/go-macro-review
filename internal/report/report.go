package report

import (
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

// Write 输出报告。分成三份：
// 汇总报告（人看的）、各轮全文（存档）、运行台账（对账用）。
func Write(dir string, m Meta) ([]string, error) {
	stamp := m.StartedAt.Format("20060102_150405")
	outDir := filepath.Join(dir, stamp)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	var written []string

	main := filepath.Join(outDir, "复盘报告.md")
	if err := os.WriteFile(main, []byte(buildMain(m)), 0o644); err != nil {
		return nil, err
	}
	written = append(written, main)

	for _, r := range m.Result.Rounds {
		p := filepath.Join(outDir, fmt.Sprintf("第%d轮_%s.md", r.Round, r.Title))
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
