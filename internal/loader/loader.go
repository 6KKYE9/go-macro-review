package loader

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Doc 一份素材文档。Content 是原样保留的全文，不做任何精简过滤。
type Doc struct {
	Path     string
	Rel      string
	Category string
	Ext      string
	Size     int64
	Chars    int
	Lines    int
	Content  string
	Note     string // 解析过程中的备注，比如 CSV 做了统计摘要附加
}

type Stats struct {
	Files      int
	TotalChars int
	TotalBytes int64
	ByCategory map[string]int
	ByExt      map[string]int
	Skipped    []string
}

type Loader struct {
	root        string
	maxFileSize int64
	workers     int
	logf        func(string, ...any)
}

func New(root string, workers int, logf func(string, ...any)) *Loader {
	if workers <= 0 {
		workers = 4
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Loader{
		root:        root,
		workers:     workers,
		maxFileSize: 512 << 20, // 单文件超过 512MB 就跳过，正常研报不可能这么大
		logf:        logf,
	}
}

// 认得出的文本类扩展名。别的一律先探测是不是二进制。
var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".csv": true, ".tsv": true,
	".json": true, ".jsonl": true, ".ndjson": true, ".xml": true, ".html": true,
	".htm": true, ".yaml": true, ".yml": true, ".log": true, ".ini": true,
	".conf": true, ".text": true, ".rst": true, ".org": true, ".tex": true,
	".sql": true, ".pdf": false, // PDF 单独处理
}

// Load 递归扫描目录，把能读的文本全读进来。
func (l *Loader) Load() ([]Doc, *Stats, error) {
	if _, err := os.Stat(l.root); err != nil {
		return nil, nil, fmt.Errorf("素材目录不可用 %s: %w", l.root, err)
	}

	var targets []string
	err := filepath.WalkDir(l.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			l.logf("遍历时跳过 %s: %v", p, err)
			return nil
		}
		if d.IsDir() {
			// 这些目录里不会有研报，别浪费时间
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".cache" ||
				strings.HasPrefix(name, ".") && name != "." {
				return filepath.SkipDir
			}
			return nil
		}
		// -init 生成的说明文件不是素材，读进去会污染分析
		if d.Name() == "说明.md" || d.Name() == "README.md" {
			return nil
		}
		targets = append(targets, p)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(targets)

	stats := &Stats{ByCategory: map[string]int{}, ByExt: map[string]int{}}
	docs := make([]Doc, len(targets))
	valid := make([]bool, len(targets))

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, l.workers)

	for i, p := range targets {
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			d, err := l.readOne(p)
			if err != nil {
				mu.Lock()
				stats.Skipped = append(stats.Skipped, fmt.Sprintf("%s (%v)", p, err))
				mu.Unlock()
				return
			}
			docs[i] = *d
			valid[i] = true
		}(i, p)
	}
	wg.Wait()

	out := make([]Doc, 0, len(docs))
	for i, ok := range valid {
		if !ok {
			continue
		}
		d := docs[i]
		out = append(out, d)
		stats.Files++
		stats.TotalChars += d.Chars
		stats.TotalBytes += d.Size
		stats.ByCategory[d.Category]++
		stats.ByExt[d.Ext]++
	}
	return out, stats, nil
}

func (l *Loader) readOne(p string) (*Doc, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if fi.Size() == 0 {
		return nil, fmt.Errorf("空文件")
	}
	if fi.Size() > l.maxFileSize {
		return nil, fmt.Errorf("文件过大 %d 字节", fi.Size())
	}

	ext := strings.ToLower(filepath.Ext(p))
	rel, _ := filepath.Rel(l.root, p)
	rel = filepath.ToSlash(rel)

	var content, note string
	switch ext {
	case ".pdf":
		content, err = extractPDFText(p)
		if err != nil {
			return nil, fmt.Errorf("PDF 解析失败: %w", err)
		}
		note = "PDF 文本抽取"
	case ".csv", ".tsv":
		content, note, err = readTabular(p, ext)
		if err != nil {
			// CSV 格式不规范就退回当普通文本读，别整个丢掉
			content, err = readPlain(p)
			if err != nil {
				return nil, err
			}
			note = "CSV 解析失败，按纯文本读入"
		}
	case ".html", ".htm":
		raw, e := readPlain(p)
		if e != nil {
			return nil, e
		}
		content = stripHTML(raw)
		note = "HTML 去标签"
	default:
		if known, ok := textExts[ext]; ok && !known {
			return nil, fmt.Errorf("不支持的格式 %s", ext)
		}
		content, err = readPlain(p)
		if err != nil {
			return nil, err
		}
		if !textExts[ext] && looksBinary(content) {
			return nil, fmt.Errorf("像是二进制文件")
		}
	}

	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("内容为空")
	}

	return &Doc{
		Path:     p,
		Rel:      rel,
		Category: categoryOf(rel),
		Ext:      ext,
		Size:     fi.Size(),
		Chars:    utf8.RuneCountInString(content),
		Lines:    strings.Count(content, "\n") + 1,
		Content:  content,
		Note:     note,
	}, nil
}

func readPlain(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	// 去掉 UTF-8 BOM，不然拼接后会在正文里冒出乱码字符
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(b) {
		// 国内下的研报常见 GBK。零依赖下没法完整解码，
		// 至少把合法的 UTF-8 片段留下，坏字节换成替换符，别整份丢掉。
		b = []byte(strings.ToValidUTF8(string(b), "\uFFFD"))
	}
	return string(b), nil
}

// readTabular 读 CSV/TSV。K 线这类表格除了原始行，
// 再附一段统计摘要——模型看几千行数字容易糊，给它算好的高低点更有用。
func readTabular(p, ext string) (string, string, error) {
	raw, err := readPlain(p)
	if err != nil {
		return "", "", err
	}
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if ext == ".tsv" {
		r.Comma = '\t'
	}
	records, err := r.ReadAll()
	if err != nil {
		return "", "", err
	}
	if len(records) == 0 {
		return "", "", fmt.Errorf("没有数据行")
	}

	var sb strings.Builder
	sb.WriteString(raw)

	if summary := summarizeNumeric(records); summary != "" {
		sb.WriteString("\n\n[本文件的数值统计摘要 · 由程序计算，原始数据已完整保留于上方]\n")
		sb.WriteString(summary)
	}
	return sb.String(), fmt.Sprintf("表格 %d 行", len(records)), nil
}

func categoryOf(rel string) string {
	parts := strings.Split(rel, "/")
	if len(parts) > 1 {
		return parts[0]
	}
	return "未分类"
}

func looksBinary(s string) bool {
	limit := 512
	if len(s) < limit {
		limit = len(s)
	}
	nul := strings.Count(s[:limit], "\x00")
	return nul > 0
}

func stripHTML(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	depth := 0
	inScript := false
	lower := strings.ToLower(s)
	for i := 0; i < len(s); i++ {
		if !inScript && (strings.HasPrefix(lower[i:], "<script") || strings.HasPrefix(lower[i:], "<style")) {
			inScript = true
		}
		if inScript && (strings.HasPrefix(lower[i:], "</script>") || strings.HasPrefix(lower[i:], "</style>")) {
			inScript = false
		}
		switch s[i] {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
				if depth == 0 {
					sb.WriteByte('\n')
				}
			}
		default:
			if depth == 0 && !inScript {
				sb.WriteByte(s[i])
			}
		}
	}
	out := sb.String()
	out = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<",
		"&gt;", ">", "&quot;", "\"", "&#39;", "'").Replace(out)
	// 连续空行压成一个，去标签后会留一堆
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}

// ReadLines 按行读，供采集器写增量文件用。
func ReadLines(p string) ([]string, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out, sc.Err()
}
