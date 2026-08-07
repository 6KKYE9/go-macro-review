package loader

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// PDF 文本抽取。零依赖前提下只能自己啃格式，
// 覆盖最常见的情况：FlateDecode 压缩的内容流 + Tj/TJ 文本操作符。
// 扫描件（纯图片）和用了 CID 字体的 PDF 抽不出来，会明确报错让你知道。

var (
	reStreamObj = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	reTJText    = regexp.MustCompile(`\((?:\\.|[^\\()])*\)`)
)

func extractPDFText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(raw, []byte("%PDF")) {
		return "", fmt.Errorf("不是 PDF 文件")
	}

	var out strings.Builder
	matches := reStreamObj.FindAllSubmatch(raw, -1)
	for _, m := range matches {
		data := m[1]
		// 先当压缩流解，解不开就当明文
		if dec, err := inflate(data); err == nil {
			data = dec
		}
		if !looksLikeContentStream(data) {
			continue
		}
		out.WriteString(parseContentStream(data))
	}

	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", fmt.Errorf("抽不出文本，可能是扫描件或用了嵌入式 CID 字体，建议先用 OCR 转成 txt 再放进素材目录")
	}
	return text, nil
}

func inflate(b []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return out, nil
}

func looksLikeContentStream(b []byte) bool {
	// 内容流里一定有 BT/ET 文本块
	return bytes.Contains(b, []byte("BT")) && bytes.Contains(b, []byte("ET"))
}

func parseContentStream(b []byte) string {
	var sb strings.Builder
	lines := bytes.Split(b, []byte("\n"))
	for _, line := range lines {
		s := string(line)
		if !strings.Contains(s, "Tj") && !strings.Contains(s, "TJ") && !strings.Contains(s, "'") {
			continue
		}
		for _, seg := range reTJText.FindAllString(s, -1) {
			sb.WriteString(unescapePDFString(seg[1 : len(seg)-1]))
		}
		// Td/TD/T* 是换行类操作符
		if strings.Contains(s, "Td") || strings.Contains(s, "TD") ||
			strings.Contains(s, "T*") || strings.Contains(s, "'") {
			sb.WriteString("\n")
		} else {
			sb.WriteString(" ")
		}
	}
	return sb.String()
}

func unescapePDFString(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			sb.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			break
		}
		i++
		switch s[i] {
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case 'b':
			sb.WriteByte('\b')
		case 'f':
			sb.WriteByte('\f')
		case '(', ')', '\\':
			sb.WriteByte(s[i])
		default:
			// 八进制转义 \ddd
			if s[i] >= '0' && s[i] <= '7' {
				end := i
				for end < len(s) && end < i+3 && s[end] >= '0' && s[end] <= '7' {
					end++
				}
				if v, err := strconv.ParseInt(s[i:end], 8, 32); err == nil {
					sb.WriteByte(byte(v))
				}
				i = end - 1
			} else {
				sb.WriteByte(s[i])
			}
		}
	}
	return sb.String()
}
