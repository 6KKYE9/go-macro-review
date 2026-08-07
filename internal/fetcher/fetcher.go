package fetcher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 这里只接公开、免费、不需要密钥的数据源。
// 金十/金投的专栏、链上巨鲸数据、交易所费率明细都需要付费订阅或有反爬，
// 程序不去硬抓，改为在素材目录里放说明文件告诉你去哪弄。

type Fetcher struct {
	dir      string
	hc       *http.Client
	logf     func(string, ...any)
	proxyURL string
}

func New(dir string, proxyURL string, logf func(string, ...any)) *Fetcher {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	tr := &http.Transport{}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &Fetcher{
		dir:  dir,
		hc:   &http.Client{Timeout: 60 * time.Second, Transport: tr},
		logf: logf,
	}
}

type Report struct {
	Source string
	Files  int
	Bytes  int64
	Err    error
}

type RunOptions struct {
	Sources        []string
	FOMCFrom       int
	KlineSymbols   []string
	KlineInterval  string
	KlineLimit     int
	FearGreedLimit int
	CoinGeckoCoins []string
	CoinGeckoDays  int
	VIXDays        int
}

func (f *Fetcher) Run(ctx context.Context, opts RunOptions) []Report {
	var reports []Report
	for _, s := range opts.Sources {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "fomc":
			reports = append(reports, f.fetchFOMC(ctx, opts.FOMCFrom))
		case "treasury":
			reports = append(reports, f.fetchTreasury(ctx, opts.FOMCFrom))
		case "klines":
			reports = append(reports, f.fetchKlines(ctx, opts.KlineSymbols, opts.KlineInterval, opts.KlineLimit))
		case "feargreed":
			reports = append(reports, f.fetchFearGreed(ctx, opts.FearGreedLimit))
		case "coingecko":
			reports = append(reports, f.fetchCoinGecko(ctx, opts.CoinGeckoCoins, opts.CoinGeckoDays))
		case "vix":
			reports = append(reports, f.fetchVIX(ctx, opts.VIXDays))
		default:
			reports = append(reports, Report{Source: s, Err: fmt.Errorf("不认识的数据源，支持: fomc/treasury/klines/feargreed/coingecko/vix")})
		}
	}
	return reports
}

func (f *Fetcher) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; go-macro-review/1.0)")
	res, err := f.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 64<<20))
}

var reFOMCLink = regexp.MustCompile(`/monetarypolicy/files/(fomcminutes\d{8})\.htm`)

// fetchFOMC 抓美联储会议纪要。federalreserve.gov 是公开站点，没有反爬。
func (f *Fetcher) fetchFOMC(ctx context.Context, fromYear int) Report {
	rep := Report{Source: "美联储会议纪要"}
	outDir := filepath.Join(f.dir, "fomc")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}

	nowYear := time.Now().Year()
	for year := fromYear; year <= nowYear; year++ {
		listURL := fmt.Sprintf("https://www.federalreserve.gov/monetarypolicy/fomchistorical%d.htm", year)
		if year >= nowYear-1 {
			listURL = "https://www.federalreserve.gov/monetarypolicy/fomccalendars.htm"
		}
		body, err := f.get(ctx, listURL)
		if err != nil {
			f.logf("拉取 %d 年纪要列表失败: %v", year, err)
			continue
		}
		links := reFOMCLink.FindAllStringSubmatch(string(body), -1)
		seen := map[string]bool{}
		for _, m := range links {
			name := m[1]
			if seen[name] {
				continue
			}
			seen[name] = true
			dateStr := strings.TrimPrefix(name, "fomcminutes")
			if len(dateStr) == 8 && dateStr[:4] != strconv.Itoa(year) && year < nowYear-1 {
				continue
			}
			target := filepath.Join(outDir, dateStr+".txt")
			if _, err := os.Stat(target); err == nil {
				continue
			}
			pageURL := "https://www.federalreserve.gov" + m[0]
			page, err := f.get(ctx, pageURL)
			if err != nil {
				f.logf("下载 %s 失败: %v", name, err)
				continue
			}
			text := htmlToText(string(page))
			if len(text) < 500 {
				continue
			}
			header := fmt.Sprintf("来源: %s\n抓取时间: %s\n会议日期: %s\n\n",
				pageURL, time.Now().Format("2006-01-02 15:04:05"), formatDate(dateStr))
			if err := os.WriteFile(target, []byte(header+text), 0o644); err != nil {
				f.logf("写入 %s 失败: %v", target, err)
				continue
			}
			rep.Files++
			rep.Bytes += int64(len(text))
			f.logf("已保存会议纪要 %s（%d 字符）", formatDate(dateStr), len([]rune(text)))
			time.Sleep(400 * time.Millisecond) // 别把人家站点打疼了
		}
	}
	if rep.Files == 0 && rep.Err == nil {
		rep.Err = fmt.Errorf("一份都没抓到，可能是网络不通或页面结构变了")
	}
	return rep
}

// fetchTreasury 抓美债收益率。财政部官方 CSV 接口，无需密钥。
func (f *Fetcher) fetchTreasury(ctx context.Context, fromYear int) Report {
	rep := Report{Source: "美债收益率"}
	outDir := filepath.Join(f.dir, "treasury")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}

	nowYear := time.Now().Year()
	for year := fromYear; year <= nowYear; year++ {
		u := fmt.Sprintf("https://home.treasury.gov/resource-center/data-chart-center/interest-rates/daily-treasury-rates.csv/%d/all?type=daily_treasury_yield_curve&field_tdr_date_value=%d&page&_format=csv", year, year)
		body, err := f.get(ctx, u)
		if err != nil {
			f.logf("拉取 %d 年美债数据失败: %v", year, err)
			continue
		}
		if len(body) < 100 || !strings.Contains(string(body), "Date") {
			f.logf("%d 年美债数据返回内容异常，跳过", year)
			continue
		}
		target := filepath.Join(outDir, fmt.Sprintf("yield_curve_%d.csv", year))
		if err := os.WriteFile(target, body, 0o644); err != nil {
			f.logf("写入失败: %v", err)
			continue
		}
		rep.Files++
		rep.Bytes += int64(len(body))
		f.logf("已保存 %d 年美债收益率曲线（%d 字节）", year, len(body))
		time.Sleep(300 * time.Millisecond)
	}
	if rep.Files == 0 && rep.Err == nil {
		rep.Err = fmt.Errorf("一份都没抓到")
	}
	return rep
}

// fetchKlines 抓币安 K 线。公开接口，单次上限 1000 根，
// 要更长历史就翻页往前拉。
func (f *Fetcher) fetchKlines(ctx context.Context, symbols []string, interval string, limit int) Report {
	rep := Report{Source: "K线数据"}
	outDir := filepath.Join(f.dir, "klines")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}
	if interval == "" {
		interval = "1h"
	}
	if limit <= 0 {
		limit = 1000
	}

	for _, sym := range symbols {
		sym = strings.ToUpper(strings.TrimSpace(sym))
		if sym == "" {
			continue
		}
		var all [][]any
		endTime := time.Now().UnixMilli()
		pages := (limit + 999) / 1000

		for p := 0; p < pages; p++ {
			batch := 1000
			if remain := limit - len(all); remain < 1000 {
				batch = remain
			}
			if batch <= 0 {
				break
			}
			u := fmt.Sprintf("https://api.binance.com/api/v3/klines?symbol=%s&interval=%s&limit=%d&endTime=%d",
				sym, interval, batch, endTime)
			body, err := f.get(ctx, u)
			if err != nil {
				f.logf("拉取 %s K线失败: %v", sym, err)
				break
			}
			var rows [][]any
			if err := json.Unmarshal(body, &rows); err != nil {
				f.logf("解析 %s K线失败: %v", sym, err)
				break
			}
			if len(rows) == 0 {
				break
			}
			all = append(rows, all...)
			// 下一页从这批最早那根再往前
			if first, ok := rows[0][0].(float64); ok {
				endTime = int64(first) - 1
			} else {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}

		if len(all) == 0 {
			continue
		}
		csvText := klinesToCSV(all)
		target := filepath.Join(outDir, fmt.Sprintf("%s_%s.csv", sym, interval))
		if err := os.WriteFile(target, []byte(csvText), 0o644); err != nil {
			f.logf("写入 %s 失败: %v", target, err)
			continue
		}
		rep.Files++
		rep.Bytes += int64(len(csvText))
		f.logf("已保存 %s %s K线共 %d 根", sym, interval, len(all))
	}
	if rep.Files == 0 && rep.Err == nil {
		rep.Err = fmt.Errorf("一份都没抓到，国内网络访问币安可能需要配 fetch.proxy_url")
	}
	return rep
}

func klinesToCSV(rows [][]any) string {
	var sb strings.Builder
	sb.WriteString("open_time,open,high,low,close,volume,close_time,quote_volume,trades,taker_buy_base,taker_buy_quote\n")
	for _, r := range rows {
		if len(r) < 11 {
			continue
		}
		openTime := int64(0)
		if v, ok := r[0].(float64); ok {
			openTime = int64(v)
		}
		closeTime := int64(0)
		if v, ok := r[6].(float64); ok {
			closeTime = int64(v)
		}
		fmt.Fprintf(&sb, "%s,%v,%v,%v,%v,%v,%s,%v,%v,%v,%v\n",
			time.UnixMilli(openTime).UTC().Format("2006-01-02 15:04:05"),
			r[1], r[2], r[3], r[4], r[5],
			time.UnixMilli(closeTime).UTC().Format("2006-01-02 15:04:05"),
			r[7], r[8], r[9], r[10])
	}
	return sb.String()
}

func formatDate(s string) string {
	if len(s) != 8 {
		return s
	}
	return s[:4] + "-" + s[4:6] + "-" + s[6:]
}

var (
	reScript = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reTag    = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpace  = regexp.MustCompile(`\n{3,}`)
)

func htmlToText(s string) string {
	s = reScript.ReplaceAllString(s, "")
	s = reTag.ReplaceAllString(s, "\n")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<",
		"&gt;", ">", "&quot;", "\"", "&#39;", "'", "&mdash;", "—").Replace(s)
	var lines []string
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			lines = append(lines, t)
		}
	}
	out := strings.Join(lines, "\n")
	return reSpace.ReplaceAllString(out, "\n\n")
}

// fetchFearGreed 从 alternative.me 拉恐惧贪婪指数。完全免费无需密钥。
func (f *Fetcher) fetchFearGreed(ctx context.Context, limit int) Report {
	rep := Report{Source: "恐惧贪婪指数"}
	outDir := filepath.Join(f.dir, "feargreed")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}

	u := fmt.Sprintf("https://api.alternative.me/fng/?limit=%d&format=json", limit)
	body, err := f.get(ctx, u)
	if err != nil {
		rep.Err = fmt.Errorf("抓取恐惧贪婪指数失败: %w", err)
		return rep
	}

	var result struct {
		Data []struct {
			Value          string `json:"value"`
			Classification string `json:"value_classification"`
			Timestamp      string `json:"timestamp"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		rep.Err = fmt.Errorf("解析恐惧贪婪指数失败: %w", err)
		return rep
	}

	var sb strings.Builder
	sb.WriteString("date,value,classification\n")
	for i := len(result.Data) - 1; i >= 0; i-- {
		d := result.Data[i]
		ts, _ := strconv.ParseInt(d.Timestamp, 10, 64)
		t := time.Unix(ts, 0).Format("2006-01-02")
		fmt.Fprintf(&sb, "%s,%s,%s\n", t, d.Value, d.Classification)
	}

	target := filepath.Join(outDir, fmt.Sprintf("fear_greed_%s.csv", time.Now().Format("20060102")))
	if err := os.WriteFile(target, []byte(sb.String()), 0o644); err != nil {
		rep.Err = err
		return rep
	}
	rep.Files = 1
	rep.Bytes = int64(sb.Len())
	f.logf("已保存恐惧贪婪指数，%d 天数据", len(result.Data))
	return rep
}

// fetchCoinGecko 拉 CoinGecko 市值历史。免费层有速率限制，注意控速。
func (f *Fetcher) fetchCoinGecko(ctx context.Context, coins []string, days int) Report {
	rep := Report{Source: "CoinGecko 市值"}
	outDir := filepath.Join(f.dir, "coingecko")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}

	for _, coin := range coins {
		coin = strings.TrimSpace(strings.ToLower(coin))
		if coin == "" {
			continue
		}
		u := fmt.Sprintf("https://api.coingecko.com/api/v3/coins/%s/market_chart?vs_currency=usd&days=%d", coin, days)
		body, err := f.get(ctx, u)
		if err != nil {
			f.logf("抓取 %s 市值失败: %v", coin, err)
			continue
		}

		var result struct {
			MarketCaps   [][]float64 `json:"market_caps"`
			TotalVolumes [][]float64 `json:"total_volumes"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			f.logf("解析 %s 市值失败: %v", coin, err)
			continue
		}

		var sb strings.Builder
		sb.WriteString("date,market_cap_usd,volume_usd\n")
		n := len(result.MarketCaps)
		if len(result.TotalVolumes) < n {
			n = len(result.TotalVolumes)
		}
		for i := 0; i < n; i++ {
			if len(result.MarketCaps[i]) < 2 {
				continue
			}
			ts := time.UnixMilli(int64(result.MarketCaps[i][0])).Format("2006-01-02")
			vol := 0.0
			if i < len(result.TotalVolumes) && len(result.TotalVolumes[i]) >= 2 {
				vol = result.TotalVolumes[i][1]
			}
			fmt.Fprintf(&sb, "%s,%.0f,%.0f\n", ts, result.MarketCaps[i][1], vol)
		}

		target := filepath.Join(outDir, fmt.Sprintf("%s_market_%s.csv", coin, time.Now().Format("20060102")))
		if err := os.WriteFile(target, []byte(sb.String()), 0o644); err != nil {
			f.logf("写入 %s 失败: %v", target, err)
			continue
		}
		rep.Files++
		rep.Bytes += int64(sb.Len())
		f.logf("已保存 %s 市值数据，%d 行", coin, n)

		time.Sleep(2 * time.Second) // CoinGecko 免费层限每分钟 10-30 次
	}
	if rep.Files == 0 && rep.Err == nil {
		rep.Err = fmt.Errorf("一份都没抓到，CoinGecko 可能限流了，过几分钟再试")
	}
	return rep
}

// fetchVIX 从 Yahoo Finance 拉 CBOE 波动率指数历史日线。免费公开，无需密钥。
func (f *Fetcher) fetchVIX(ctx context.Context, limit int) Report {
	rep := Report{Source: "VIX 恐慌指数"}
	outDir := filepath.Join(f.dir, "vix")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		rep.Err = err
		return rep
	}

	period2 := time.Now().Unix()
	period1 := time.Now().AddDate(-2, 0, 0).Unix()
	u := fmt.Sprintf("https://query1.finance.yahoo.com/v7/finance/download/%%5EVIX?period1=%d&period2=%d&interval=1d&events=history", period1, period2)
	body, err := f.get(ctx, u)
	if err != nil {
		rep.Err = fmt.Errorf("抓取 VIX 失败: %w", err)
		return rep
	}

	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], "Date") {
		rep.Err = fmt.Errorf("VIX 返回内容异常，可能是 Yahoo 接口变动了")
		return rep
	}
	if limit > 0 && len(lines)-1 > limit {
		lines = append([]string{lines[0]}, lines[len(lines)-limit:]...)
	}

	content := strings.Join(lines, "\n")
	target := filepath.Join(outDir, fmt.Sprintf("vix_%s.csv", time.Now().Format("20060102")))
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		rep.Err = err
		return rep
	}
	rep.Files = 1
	rep.Bytes = int64(len(content))
	f.logf("已保存 VIX 数据，%d 条", len(lines)-1)
	return rep
}
