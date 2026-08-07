package loader

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLoadRecursive(t *testing.T) {
	root := setup(t, map[string]string{
		"fomc/2023/a.txt":  "会议纪要内容",
		"fomc/2024/b.md":   "# 标题\n正文",
		"klines/btc.csv":   "time,close\n2024-01-01,42000\n2024-01-02,43000\n",
		"deep/a/b/c/d.txt": "很深的文件",
	})
	docs, stats, err := New(root, 4, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Files != 4 {
		t.Errorf("应读到 4 份，实际 %d", stats.Files)
	}
	// 类目按顶层目录划分
	found := map[string]bool{}
	for _, d := range docs {
		found[d.Category] = true
	}
	for _, want := range []string{"fomc", "klines", "deep"} {
		if !found[want] {
			t.Errorf("缺少类目 %s", want)
		}
	}
}

func TestContentPreservedExactly(t *testing.T) {
	// 核心要求：一个字都不能改
	original := "第一行\n第二行  带尾随空格  \n\n\n多个空行\n特殊字符 !@#$%^&*() 数字 12345.6789\n"
	root := setup(t, map[string]string{"x/a.txt": original})
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("应读到 1 份，实际 %d", len(docs))
	}
	if docs[0].Content != original {
		t.Errorf("内容被改动了\n原文: %q\n读到: %q", original, docs[0].Content)
	}
}

func TestBOMStripped(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.txt")
	// UTF-8 BOM 不去掉的话拼接后正文开头会冒出乱码
	if err := os.WriteFile(p, append([]byte{0xEF, 0xBB, 0xBF}, []byte("正常内容")...), 0o644); err != nil {
		t.Fatal(err)
	}
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("应读到 1 份")
	}
	if docs[0].Content != "正常内容" {
		t.Errorf("BOM 没去掉: %q", docs[0].Content)
	}
}

func TestCSVGetsNumericSummary(t *testing.T) {
	csv := "date,close,volume\n" +
		"2024-01-01,42000,100\n" +
		"2024-01-02,45000,200\n" +
		"2024-01-03,41000,150\n"
	root := setup(t, map[string]string{"k/btc.csv": csv})
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	c := docs[0].Content
	// 原始数据必须完整保留
	if !strings.Contains(c, "2024-01-02,45000,200") {
		t.Error("CSV 原始行丢了")
	}
	// 摘要要算对最高最低
	if !strings.Contains(c, "统计摘要") {
		t.Error("没有生成统计摘要")
	}
	if !strings.Contains(c, "45000") || !strings.Contains(c, "41000") {
		t.Errorf("摘要里缺少最高最低值:\n%s", c)
	}
}

func TestMalformedCSVFallsBackToPlainText(t *testing.T) {
	// 格式坏掉的 CSV 不能整份丢弃
	bad := "a,b,c\n\"未闭合的引号,1,2\n正常行,3,4\n"
	root := setup(t, map[string]string{"k/bad.csv": bad})
	docs, stats, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("格式坏的 CSV 应该退回纯文本读入，而不是跳过。跳过列表: %v", stats.Skipped)
	}
	if !strings.Contains(docs[0].Content, "正常行") {
		t.Error("退回纯文本后内容不完整")
	}
}

func TestEmptyFileSkipped(t *testing.T) {
	root := setup(t, map[string]string{
		"a.txt": "",
		"b.txt": "有内容",
	})
	docs, stats, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Errorf("空文件应跳过，只留 1 份，实际 %d", len(docs))
	}
	if len(stats.Skipped) != 1 {
		t.Errorf("跳过记录应有 1 条，实际 %d", len(stats.Skipped))
	}
}

func TestBinaryFileSkipped(t *testing.T) {
	root := t.TempDir()
	// 带 NUL 字节的伪二进制文件
	if err := os.WriteFile(filepath.Join(root, "a.bin"),
		[]byte{0x00, 0x01, 0x02, 0xFF, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 0 {
		t.Errorf("二进制文件应跳过，实际读入 %d 份", len(docs))
	}
}

func TestGitDirIgnored(t *testing.T) {
	root := setup(t, map[string]string{
		".git/config":       "[core]",
		"node_modules/a.js": "code",
		"real.txt":          "真实素材",
	})
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		for _, d := range docs {
			t.Logf("读到: %s", d.Rel)
		}
		t.Errorf(".git 和 node_modules 应该跳过，只留 1 份，实际 %d", len(docs))
	}
}

func TestHTMLStripped(t *testing.T) {
	html := `<html><head><style>body{color:red}</style></head>
<body><h1>标题</h1><p>段落内容</p><script>alert(1)</script></body></html>`
	root := setup(t, map[string]string{"c/a.html": html})
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	c := docs[0].Content
	if !strings.Contains(c, "标题") || !strings.Contains(c, "段落内容") {
		t.Errorf("正文丢了: %q", c)
	}
	if strings.Contains(c, "alert(1)") || strings.Contains(c, "color:red") {
		t.Errorf("script/style 内容没清掉: %q", c)
	}
	if strings.Contains(c, "<h1>") {
		t.Errorf("标签没去干净: %q", c)
	}
}

func TestGuideFilesExcluded(t *testing.T) {
	// -init 会在每个素材子目录放说明.md，那些不是素材，
	// 读进去会让模型以为"去哪下数据"也是分析对象
	root := setup(t, map[string]string{
		"fomc/说明.md":     "# 美联储会议纪要\n跑 -fetch 会自动抓",
		"fomc/README.md": "别的说明",
		"fomc/真实纪要.txt":  "会议决定维持利率不变",
	})
	docs, _, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		for _, d := range docs {
			t.Logf("读到: %s", d.Rel)
		}
		t.Fatalf("说明文件应排除，只留 1 份真实素材，实际 %d", len(docs))
	}
	if !strings.Contains(docs[0].Content, "维持利率") {
		t.Errorf("留下的不是真实素材: %q", docs[0].Content)
	}
}

func TestMissingRootReturnsError(t *testing.T) {
	_, _, err := New(filepath.Join(t.TempDir(), "不存在"), 1, nil).Load()
	if err == nil {
		t.Error("素材目录不存在时应该明确报错")
	}
}

func TestStatsCharCount(t *testing.T) {
	root := setup(t, map[string]string{
		"a.txt": "12345",
		"b.txt": "中文五个字",
	})
	_, stats, err := New(root, 1, nil).Load()
	if err != nil {
		t.Fatal(err)
	}
	// 按字符数算，不是字节数——中文一个字 3 字节，算错会差三倍
	if stats.TotalChars != 10 {
		t.Errorf("总字符数应为 10，实际 %d", stats.TotalChars)
	}
}

func TestConcurrentLoadIsStable(t *testing.T) {
	// 并发读的结果顺序必须稳定，否则每次分块结果不一样，没法复现
	files := map[string]string{}
	for i := 0; i < 50; i++ {
		files[filepath.Join("cat", string(rune('a'+i%26))+string(rune('0'+i/26))+".txt")] =
			strings.Repeat("x", 100+i)
	}
	root := setup(t, files)

	var first []string
	for run := 0; run < 3; run++ {
		docs, _, err := New(root, 8, nil).Load()
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, d := range docs {
			order = append(order, d.Rel)
		}
		if run == 0 {
			first = order
			continue
		}
		if len(order) != len(first) {
			t.Fatalf("第 %d 次读到 %d 份，首次 %d 份", run, len(order), len(first))
		}
		for i := range order {
			if order[i] != first[i] {
				t.Fatalf("并发读顺序不稳定：第 %d 位 %q vs %q", i, order[i], first[i])
			}
		}
	}
}
