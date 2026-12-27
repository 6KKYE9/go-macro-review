package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "不存在.yaml"))
	if err != nil {
		t.Fatalf("配置文件不存在时不该报错: %v", err)
	}
	if c.Review.Rounds != 5 {
		t.Errorf("默认轮次应为 5，得到 %d", c.Review.Rounds)
	}
}

func TestParseNestedAndList(t *testing.T) {
	p := writeTemp(t, `
project:
  name: 测试项目

model:
  base_url: https://example.com/v1
  temperature: 0.7
  max_tokens: 4096

review:
  rounds: 3
  indicators:
    - RSI
    - MACD
    - 资金费率

fetch:
  enabled: true
  klines:
    symbols:
      - BTCUSDT
    interval: 4h
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Project.Name != "测试项目" {
		t.Errorf("name = %q", c.Project.Name)
	}
	if c.Model.Temperature != 0.7 {
		t.Errorf("temperature = %v", c.Model.Temperature)
	}
	if c.Review.Rounds != 3 {
		t.Errorf("rounds = %d", c.Review.Rounds)
	}
	if len(c.Review.Indicators) != 3 || c.Review.Indicators[2] != "资金费率" {
		t.Errorf("indicators = %v", c.Review.Indicators)
	}
	if !c.Fetch.Enabled {
		t.Error("fetch.enabled 应为 true")
	}
	// 三层嵌套是解析器最容易出错的地方
	if len(c.Fetch.Klines.Symbols) != 1 || c.Fetch.Klines.Symbols[0] != "BTCUSDT" {
		t.Errorf("klines.symbols = %v", c.Fetch.Klines.Symbols)
	}
	if c.Fetch.Klines.Interval != "4h" {
		t.Errorf("interval = %q", c.Fetch.Klines.Interval)
	}
}

func TestTrailingCommentStripped(t *testing.T) {
	p := writeTemp(t, `
model:
  name: gpt-4o   # 这是注释
  base_url: https://api.example.com/v1#frag
review:
  rounds: 2 # 另一个注释
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Model.Name != "gpt-4o" {
		t.Errorf("行尾注释没去干净: %q", c.Model.Name)
	}
	// URL 里的 # 前面没空格，不该被当注释切掉
	if c.Model.BaseURL != "https://api.example.com/v1#frag" {
		t.Errorf("URL 里的 # 被误当注释: %q", c.Model.BaseURL)
	}
	if c.Review.Rounds != 2 {
		t.Errorf("rounds = %d", c.Review.Rounds)
	}
}

func TestQuotedValues(t *testing.T) {
	p := writeTemp(t, `
git:
  commit_message: "自动提交: 带冒号的消息"
  branch: 'main'
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Git.CommitMessage != "自动提交: 带冒号的消息" {
		t.Errorf("引号内含冒号的值被切坏: %q", c.Git.CommitMessage)
	}
	if c.Git.Branch != "main" {
		t.Errorf("单引号没去掉: %q", c.Git.Branch)
	}
}

func TestReserveOutputTooLarge(t *testing.T) {
	p := writeTemp(t, `
context:
  max_tokens: 8000
  reserve_output: 8000
`)
	if _, err := Load(p); err == nil {
		t.Error("reserve_output 等于 max_tokens 时应该报错，否则输入没有空间")
	}
}

func TestTooManyRoundsRejected(t *testing.T) {
	p := writeTemp(t, `
review:
  rounds: 50
`)
	if _, err := Load(p); err == nil {
		t.Error("轮次过多应该拦下来，不然是在烧钱")
	}
}

func TestEnvOverridesFile(t *testing.T) {
	p := writeTemp(t, `
model:
  api_key: 文件里的key
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Model.APIKey != "文件里的key" {
		t.Fatalf("先确认文件读到了: %q", c.Model.APIKey)
	}
	t.Setenv("MACRO_API_KEY", "环境变量的key")
	c.ApplyEnv()
	if c.Model.APIKey != "环境变量的key" {
		t.Errorf("环境变量应该覆盖文件: %q", c.Model.APIKey)
	}
}

func TestMockModeWhenNoKey(t *testing.T) {
	c, _ := Load("")
	if !c.MockMode() {
		t.Error("没配 key 时应进入模拟模式")
	}
	c.Model.APIKey = "sk-xxx"
	if c.MockMode() {
		t.Error("配了 key 就不该是模拟模式")
	}
	// 只有空格也算没配
	c.Model.APIKey = "   "
	if !c.MockMode() {
		t.Error("空白 key 应视为没配")
	}
}

func TestInputBudget(t *testing.T) {
	c, _ := Load("")
	c.Context.MaxTokens = 100000
	c.Context.ReserveOutput = 8000
	c.Context.CharsPerToken = 2.0
	if got := c.InputBudgetTokens(); got != 92000 {
		t.Errorf("token 预算 = %d，应为 92000", got)
	}
	if got := c.InputBudgetChars(); got != 184000 {
		t.Errorf("字符预算 = %d，应为 184000", got)
	}
}

func TestAbsPathsKeepsAbsolute(t *testing.T) {
	c, _ := Load("")
	abs := filepath.Join(t.TempDir(), "别的地方")
	c.Paths.Materials = abs
	c.Paths.Reports = "reports"
	// 用当前系统风格的绝对路径当 base，Windows 的 C:\base 在 Linux 上不算绝对路径
	base := filepath.Join(t.TempDir(), "base")
	c.AbsPaths(base)
	if c.Paths.Materials != abs {
		t.Errorf("绝对路径不该被改: %q", c.Paths.Materials)
	}
	if !filepath.IsAbs(c.Paths.Reports) || c.Paths.Reports != filepath.Join(base, "reports") {
		t.Errorf("相对路径应展开为绝对: %q", c.Paths.Reports)
	}
}

func TestBaseURLTrailingSlashTrimmed(t *testing.T) {
	p := writeTemp(t, `
model:
  base_url: https://api.example.com/v1/
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	// 不去掉的话拼出来是 //chat/completions
	if c.Model.BaseURL != "https://api.example.com/v1" {
		t.Errorf("末尾斜杠没去掉: %q", c.Model.BaseURL)
	}
}

func TestReportFormatValidation(t *testing.T) {
	p := writeTemp(t, `
report:
  format: pdf
`)
	if _, err := Load(p); err == nil {
		t.Error("不支持的格式应该报错")
	}
}

func TestReportFormatAll(t *testing.T) {
	p := writeTemp(t, `
report:
  format: all
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Report.Format != "all" {
		t.Errorf("format = %q", c.Report.Format)
	}
}

func TestReviewTemperatureDecay(t *testing.T) {
	p := writeTemp(t, `
review:
  temperature_decay: 0.05
  round_themes:
    - 我的主题一
    - 我的主题二
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Review.TemperatureDecay != 0.05 {
		t.Errorf("decay = %v", c.Review.TemperatureDecay)
	}
	if len(c.Review.RoundThemes) != 2 || c.Review.RoundThemes[0] != "我的主题一" {
		t.Errorf("round_themes = %v", c.Review.RoundThemes)
	}
}

func TestNewFetchSources(t *testing.T) {
	p := writeTemp(t, `
fetch:
  feargreed:
    limit: 200
  coingecko:
    coins:
      - bitcoin
      - tether
    days: 730
  vix:
    days: 1000
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Fetch.FearGreed.Limit != 200 {
		t.Errorf("feargreed.limit = %d", c.Fetch.FearGreed.Limit)
	}
	if len(c.Fetch.CoinGecko.Coins) != 2 || c.Fetch.CoinGecko.Coins[1] != "tether" {
		t.Errorf("coingecko.coins = %v", c.Fetch.CoinGecko.Coins)
	}
	if c.Fetch.CoinGecko.Days != 730 {
		t.Errorf("coingecko.days = %d", c.Fetch.CoinGecko.Days)
	}
	if c.Fetch.VIX.Days != 1000 {
		t.Errorf("vix.days = %d", c.Fetch.VIX.Days)
	}
}

func TestFetchDefaultsWhenZero(t *testing.T) {
	c, _ := Load("")
	if c.Fetch.FearGreed.Limit != 365 {
		t.Errorf("默认 feargreed.limit 应为 365，实际 %d", c.Fetch.FearGreed.Limit)
	}
	if len(c.Fetch.CoinGecko.Coins) != 2 {
		t.Errorf("默认 coingecko.coins 应有 2 个，实际 %d", len(c.Fetch.CoinGecko.Coins))
	}
	if c.Fetch.CoinGecko.Days != 365 {
		t.Errorf("默认 coingecko.days 应为 365，实际 %d", c.Fetch.CoinGecko.Days)
	}
	if c.Fetch.VIX.Days != 500 {
		t.Errorf("默认 vix.days 应为 500，实际 %d", c.Fetch.VIX.Days)
	}
}

func TestTemperatureDecayOutOfRange(t *testing.T) {
	for _, v := range []string{"1.0", "1.5", "-0.1"} {
		p := writeTemp(t, `
review:
  temperature_decay: `+v+`
`)
		if _, err := Load(p); err == nil {
			t.Errorf("temperature_decay=%s 应报错", v)
		}
	}
}

func TestInlineMapSimple(t *testing.T) {
	// 单层内联映射
	p := writeTemp(t, `report: {format: json}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Report.Format != "json" {
		t.Errorf("format = %q", c.Report.Format)
	}
}

func TestInlineMapMultiple(t *testing.T) {
	// 多个 key=value 对，不同类型
	p := writeTemp(t, `model: {base_url: 'https://x.com', temperature: 0.7, max_tokens: 4096, concurrency: 5}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Model.BaseURL != "https://x.com" {
		t.Errorf("base_url = %q", c.Model.BaseURL)
	}
	if c.Model.Temperature != 0.7 {
		t.Errorf("temperature = %v", c.Model.Temperature)
	}
	if c.Model.MaxTokens != 4096 {
		t.Errorf("max_tokens = %d", c.Model.MaxTokens)
	}
	if c.Model.Concurrency != 5 {
		t.Errorf("concurrency = %d", c.Model.Concurrency)
	}
}

func TestInlineMapCommaInQuotes(t *testing.T) {
	// 引号里的逗号不该被当成分隔符
	p := writeTemp(t, `git: {commit_message: "自动提交: 数据更新, 复盘已完成", branch: main}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Git.CommitMessage != "自动提交: 数据更新, 复盘已完成" {
		t.Errorf("commit_message = %q", c.Git.CommitMessage)
	}
	if c.Git.Branch != "main" {
		t.Errorf("branch = %q", c.Git.Branch)
	}
}

func TestInlineMapEmpty(t *testing.T) {
	// 空内联 map 不该崩，取默认值
	p := writeTemp(t, `report: {}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Report.Format != "markdown" {
		t.Errorf("空内联时 format 应为默认 markdown，实际 %q", c.Report.Format)
	}
}

func TestInlineMapCompactConfig(t *testing.T) {
	// smoke test 里用的那种极简写法，关键字段都要读到
	p := writeTemp(t, `
project:
  name: 紧凑测试
paths: {materials: mat, reports: rep, logs: lg}
model: {base_url: 'https://api.x.com', api_key: '', name: gpt, temperature: 0.5, max_tokens: 8192}
context: {max_tokens: 100000, reserve_output: 8000}
review: {rounds: 3, min_words_cn: 500, focus_years: 2, temperature_decay: 0.05}
report: {format: all}
git: {enabled: false}
log: {level: error}
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Project.Name != "紧凑测试" {
		t.Errorf("name = %q", c.Project.Name)
	}
	if c.Paths.Materials != "mat" {
		t.Errorf("materials = %q", c.Paths.Materials)
	}
	if c.Paths.Reports != "rep" {
		t.Errorf("reports = %q", c.Paths.Reports)
	}
	if c.Model.BaseURL != "https://api.x.com" {
		t.Errorf("base_url = %q", c.Model.BaseURL)
	}
	if c.Model.Name != "gpt" {
		t.Errorf("name = %q", c.Model.Name)
	}
	if c.Model.Temperature != 0.5 {
		t.Errorf("temperature = %v", c.Model.Temperature)
	}
	if c.Model.MaxTokens != 8192 {
		t.Errorf("max_tokens = %d", c.Model.MaxTokens)
	}
	if c.Context.MaxTokens != 100000 {
		t.Errorf("context max_tokens = %d", c.Context.MaxTokens)
	}
	if c.Context.ReserveOutput != 8000 {
		t.Errorf("reserve_output = %d", c.Context.ReserveOutput)
	}
	if c.Review.Rounds != 3 {
		t.Errorf("rounds = %d", c.Review.Rounds)
	}
	if c.Review.MinWordsCN != 500 {
		t.Errorf("min_words_cn = %d", c.Review.MinWordsCN)
	}
	if c.Review.FocusYears != 2 {
		t.Errorf("focus_years = %d", c.Review.FocusYears)
	}
	if c.Review.TemperatureDecay != 0.05 {
		t.Errorf("temperature_decay = %v", c.Review.TemperatureDecay)
	}
	if c.Report.Format != "all" {
		t.Errorf("format = %q", c.Report.Format)
	}
	if c.Git.Enabled {
		t.Error("git.enabled 应为 false")
	}
	if c.Log.Level != "error" {
		t.Errorf("log.level = %q", c.Log.Level)
	}
}

func TestTemperatureDecayValidRange(t *testing.T) {
	p := writeTemp(t, `
review:
  temperature_decay: 0.05
`)
	c, err := Load(p)
	if err != nil {
		t.Fatalf("0.05 是合法值，不应报错: %v", err)
	}
	if c.Review.TemperatureDecay != 0.05 {
		t.Errorf("decay = %v", c.Review.TemperatureDecay)
	}
	// 0 表示不衰减
	c2, err := Load(writeTemp(t, `review: {temperature_decay: 0}`))
	if err != nil {
		t.Fatalf("0 是合法值: %v", err)
	}
	if c2.Review.TemperatureDecay != 0 {
		t.Errorf("decay 应为 0，实际 %v", c2.Review.TemperatureDecay)
	}
}
