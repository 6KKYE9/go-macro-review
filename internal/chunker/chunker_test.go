package chunker

import (
	"strings"
	"testing"

	"go-macro-review/internal/loader"
)

func mkDoc(rel, cat, content string) loader.Doc {
	return loader.Doc{
		Rel:      rel,
		Category: cat,
		Ext:      ".txt",
		Chars:    len([]rune(content)),
		Content:  content,
	}
}

func TestPlanGroupsByCategory(t *testing.T) {
	docs := []loader.Doc{
		mkDoc("fomc/a.txt", "fomc", strings.Repeat("美", 100)),
		mkDoc("fomc/b.txt", "fomc", strings.Repeat("联", 100)),
		mkDoc("klines/c.csv", "klines", strings.Repeat("1", 100)),
	}
	p := NewPlanner(100000, 1.6, 200)
	chunks, err := p.Plan(docs)
	if err != nil {
		t.Fatal(err)
	}
	// 预算充足时同类目应该合并，不同类目不能混在一个包里
	for _, c := range chunks {
		cats := map[string]bool{}
		for range c.Docs {
			cats[c.Category] = true
		}
		if len(cats) > 1 {
			t.Errorf("包 %d 混了多个类目", c.Index)
		}
	}
	if len(chunks) != 2 {
		t.Errorf("两个类目应编成 2 个包，得到 %d", len(chunks))
	}
}

func TestPlanSplitsOversizedDoc(t *testing.T) {
	// 单份文档远超预算，必须切片而不是丢弃
	big := strings.Repeat("这是一段测试文本。\n\n", 2000)
	docs := []loader.Doc{mkDoc("big/huge.txt", "big", big)}

	p := NewPlanner(3000, 1.6, 100)
	chunks, err := p.Plan(docs)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 2 {
		t.Fatalf("超长文档应切成多片，只得到 %d 片", len(chunks))
	}
	for _, c := range chunks {
		if c.Chars > 3000+500 {
			t.Errorf("片段 %d 有 %d 字符，超出预算太多", c.Index, c.Chars)
		}
	}
}

func TestSplitPreservesAllContent(t *testing.T) {
	// 切片最要命的 bug 是丢内容。这里逐字符核对没丢东西。
	var sb strings.Builder
	for i := 0; i < 500; i++ {
		sb.WriteString("第")
		sb.WriteString(string(rune('A' + i%26)))
		sb.WriteString("段内容。\n\n")
	}
	original := sb.String()
	docs := []loader.Doc{mkDoc("t/doc.txt", "t", original)}

	p := NewPlanner(2000, 1.6, 0) // overlap=0 便于精确核对
	chunks, err := p.Plan(docs)
	if err != nil {
		t.Fatal(err)
	}

	var recovered strings.Builder
	for _, c := range chunks {
		body := c.Body
		idx := strings.Index(body, "字符 ")
		if idx < 0 {
			t.Fatal("切片没带位置标记")
		}
		nl := strings.Index(body[idx:], "\n")
		recovered.WriteString(strings.TrimSuffix(body[idx+nl+1:], "\n\n"))
	}
	if recovered.String() != original {
		t.Errorf("切片后内容对不上：原文 %d 字符，还原 %d 字符",
			len([]rune(original)), len([]rune(recovered.String())))
	}
}

func TestSplitWithOverlapCoversEverything(t *testing.T) {
	// 带 overlap 时会有重复，但绝不能有遗漏
	original := strings.Repeat("abcdefghij", 1000)
	docs := []loader.Doc{mkDoc("t/doc.txt", "t", original)}

	p := NewPlanner(1500, 1.6, 100)
	chunks, err := p.Plan(docs)
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, c := range chunks {
		joined += c.Body
	}
	// 抽样检查原文各处片段都能在结果里找到
	runes := []rune(original)
	for i := 0; i < len(runes)-50; i += 500 {
		probe := string(runes[i : i+50])
		if !strings.Contains(joined, probe) {
			t.Errorf("原文第 %d 位起的内容丢了", i)
		}
	}
}

func TestBacktrackPrefersParagraphBoundary(t *testing.T) {
	runes := []rune("aaaaa\n\nbbbbbbbbbb")
	got := backtrackBoundary(runes, 0, 15)
	if got != 6 {
		t.Errorf("应在段落边界 6 处切，实际切在 %d", got)
	}
}

func TestBacktrackHardCutWhenNoBoundary(t *testing.T) {
	// 一整块没有任何分隔符时不能死循环，得硬切
	runes := []rune(strings.Repeat("a", 100))
	got := backtrackBoundary(runes, 0, 50)
	if got != 50 {
		t.Errorf("没有边界时应硬切在 50，实际 %d", got)
	}
}

func TestPlanRejectsTinyBudget(t *testing.T) {
	docs := []loader.Doc{mkDoc("a.txt", "x", "内容")}
	p := NewPlanner(100, 1.6, 0)
	if _, err := p.Plan(docs); err == nil {
		t.Error("预算过小应该报错提示调大配置")
	}
}

func TestPlanRejectsEmptyInput(t *testing.T) {
	p := NewPlanner(10000, 1.6, 0)
	if _, err := p.Plan(nil); err == nil {
		t.Error("没有素材时应该明确报错")
	}
}

func TestChunkCarriesDocPaths(t *testing.T) {
	docs := []loader.Doc{
		mkDoc("fomc/2023.txt", "fomc", "内容一"),
		mkDoc("fomc/2024.txt", "fomc", "内容二"),
	}
	p := NewPlanner(100000, 1.6, 0)
	chunks, _ := p.Plan(docs)
	if len(chunks) != 1 {
		t.Fatalf("应合成 1 个包，得到 %d", len(chunks))
	}
	if len(chunks[0].Docs) != 2 {
		t.Errorf("包里应记录 2 份文档，得到 %v", chunks[0].Docs)
	}
	// 文档头必须带路径，不然模型没法标注出处
	if !strings.Contains(chunks[0].Body, "fomc/2023.txt") {
		t.Error("正文里缺少文档路径")
	}
}

func TestEstimateTokens(t *testing.T) {
	p := NewPlanner(10000, 2.0, 0)
	if got := p.EstimateTokens(strings.Repeat("字", 100)); got != 50 {
		t.Errorf("按 2.0 字符每 token 算，100 字符应为 50，得到 %d", got)
	}
}
