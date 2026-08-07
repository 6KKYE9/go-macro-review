package loader

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// summarizeNumeric 给表格的数值列算一份统计摘要。
// 上千行 K 线丢给模型，它很难自己数出最高最低点在哪；
// 这里先算好，摘要跟原始数据一起送过去。
func summarizeNumeric(records [][]string) string {
	if len(records) < 2 {
		return ""
	}
	header := records[0]
	body := records[1:]

	// 表头如果本身就是数字，说明这文件没表头，自己编列名
	if allNumeric(header) {
		body = records
		header = make([]string, len(records[0]))
		for i := range header {
			header[i] = fmt.Sprintf("列%d", i+1)
		}
	}

	type colStat struct {
		name           string
		count          int
		min, max, sum  float64
		minRow, maxRow int
		first, last    float64
		hasFirst       bool
		values         []float64
	}

	stats := make([]*colStat, len(header))
	for i, h := range header {
		stats[i] = &colStat{name: strings.TrimSpace(h), min: math.Inf(1), max: math.Inf(-1)}
	}

	for ri, row := range body {
		for ci, cell := range row {
			if ci >= len(stats) {
				break
			}
			v, ok := parseNum(cell)
			if !ok {
				continue
			}
			s := stats[ci]
			s.count++
			s.sum += v
			s.values = append(s.values, v)
			if v < s.min {
				s.min, s.minRow = v, ri+1
			}
			if v > s.max {
				s.max, s.maxRow = v, ri+1
			}
			if !s.hasFirst {
				s.first, s.hasFirst = v, true
			}
			s.last = v
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "数据行数: %d\n", len(body))
	any := false
	for _, s := range stats {
		// 数值占比太低的列多半是文本列，跳过
		if s.count < 2 || float64(s.count)/float64(len(body)) < 0.5 {
			continue
		}
		any = true
		mean := s.sum / float64(s.count)
		fmt.Fprintf(&sb, "列[%s]: 有效值%d 最小%.6g(第%d行) 最大%.6g(第%d行) 均值%.6g 首值%.6g 末值%.6g",
			s.name, s.count, s.min, s.minRow, s.max, s.maxRow, mean, s.first, s.last)
		if s.first != 0 {
			fmt.Fprintf(&sb, " 区间涨跌%.2f%%", (s.last-s.first)/math.Abs(s.first)*100)
		}
		fmt.Fprintf(&sb, " 标准差%.6g 中位数%.6g\n", stddev(s.values, mean), median(s.values))
	}
	if !any {
		return ""
	}
	return sb.String()
}

func allNumeric(row []string) bool {
	n := 0
	for _, c := range row {
		if _, ok := parseNum(c); ok {
			n++
		}
	}
	return len(row) > 0 && n == len(row)
}

func parseNum(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	// 金融数据常见千分位和百分号
	s = strings.ReplaceAll(s, ",", "")
	pct := strings.HasSuffix(s, "%")
	s = strings.TrimSuffix(s, "%")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if pct {
		return v, true
	}
	return v, true
}

func stddev(vs []float64, mean float64) float64 {
	if len(vs) < 2 {
		return 0
	}
	var sum float64
	for _, v := range vs {
		d := v - mean
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(vs)-1))
}

func median(vs []float64) float64 {
	if len(vs) == 0 {
		return 0
	}
	c := append([]float64(nil), vs...)
	sort.Float64s(c)
	n := len(c)
	if n%2 == 1 {
		return c[n/2]
	}
	return (c[n/2-1] + c[n/2]) / 2
}
