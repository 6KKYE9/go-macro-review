package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Project Project
	Paths   Paths
	Model   Model
	Context Context
	Review  Review
	Fetch   Fetch
	Git     Git
	Log     Log
	Report  Report
}

type Project struct {
	Name string
}

type Paths struct {
	Materials string
	Reports   string
	Logs      string
	Cache     string
}

type Model struct {
	Provider    string
	BaseURL     string
	APIKey      string
	Name        string
	Temperature float64
	MaxTokens   int
	TimeoutSec  int
	Retry       int
	Concurrency int
}

type Context struct {
	MaxTokens       int
	ReserveOutput   int
	CharsPerToken   float64
	ChunkOverlap    int
	MergeSmallFiles bool
}

type Review struct {
	Rounds           int
	MinWordsCN       int
	Indicators       []string
	FocusYears       int
	SkipMapPhase     bool
	TemperatureDecay float64  // 每轮温度衰减幅度，0 不衰减
	RoundThemes      []string // 自定义每轮主题，空则用默认
}

type Fetch struct {
	Enabled   bool
	Sources   []string
	FOMCFrom  int
	Klines    Klines
	FearGreed FearGreed
	CoinGecko CoinGecko
	VIX       VIX
	ProxyURL  string
}

type Klines struct {
	Symbols  []string
	Interval string
	Limit    int
}

type FearGreed struct {
	Limit int // 天数，默认 365
}

type CoinGecko struct {
	Coins []string // 币种ID，如 ["bitcoin","ethereum"]
	Days  int      // 天数，默认 365
}

type VIX struct {
	Days int // 数据点数，默认 500
}

type Git struct {
	Enabled       bool
	RemoteURL     string
	Branch        string
	CommitMessage string
	UserName      string
	UserEmail     string
	AutoPush      bool
}

type Log struct {
	Level        string
	DumpRequest  bool
	DumpResponse bool
	MaxDumpChars int
	ConsoleColor bool
	KeepDays     int
}

type Report struct {
	Format string // markdown / json / html / all
}

// Load 读配置文件。文件不存在时不报错，直接用默认值，
// 这样第一次跑 init 之前也能启动。
func Load(path string) (*Config, error) {
	c := defaults()
	if path == "" {
		return c, nil
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return c, nil
	}
	root, err := parseYAML(path)
	if err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	apply(c, root)
	if err := c.normalize(); err != nil {
		return nil, err
	}
	return c, nil
}

func defaults() *Config {
	return &Config{
		Project: Project{Name: "go-macro-review"},
		Paths: Paths{
			Materials: "materials",
			Reports:   "reports",
			Logs:      "logs",
			Cache:     ".cache",
		},
		Model: Model{
			Provider:    "openai",
			BaseURL:     "https://api.deepseek.com/v1",
			Name:        "deepseek-chat",
			Temperature: 0.3,
			MaxTokens:   8192,
			TimeoutSec:  600,
			Retry:       3,
			Concurrency: 3,
		},
		Context: Context{
			MaxTokens:       128000,
			ReserveOutput:   8192,
			CharsPerToken:   1.6,
			ChunkOverlap:    200,
			MergeSmallFiles: true,
		},
		Review: Review{
			Rounds:           5,
			MinWordsCN:       10000,
			Indicators:       []string{"RSI", "MACD", "EMA", "资金费率", "美债收益率", "美元指数"},
			FocusYears:       3,
			TemperatureDecay: 0.0,
		},
		Fetch: Fetch{
			Enabled:  false,
			Sources:  []string{"fomc", "treasury", "klines"},
			FOMCFrom: 2021,
			Klines: Klines{
				Symbols:  []string{"BTCUSDT", "ETHUSDT"},
				Interval: "1h",
				Limit:    1000,
			},
			FearGreed: FearGreed{Limit: 365},
			CoinGecko: CoinGecko{
				Coins: []string{"bitcoin", "ethereum"},
				Days:  365,
			},
			VIX: VIX{Days: 500},
		},
		Git: Git{
			Enabled:       true,
			Branch:        "main",
			CommitMessage: "自动提交：宏观复盘流程运行完成",
			AutoPush:      true,
		},
		Log: Log{
			Level:        "info",
			DumpRequest:  true,
			DumpResponse: true,
			MaxDumpChars: 0,
			ConsoleColor: true,
			KeepDays:     30,
		},
		Report: Report{
			Format: "markdown",
		},
	}
}

func apply(c *Config, r *node) {
	c.Project.Name = r.str(c.Project.Name, "project", "name")

	c.Paths.Materials = r.str(c.Paths.Materials, "paths", "materials")
	c.Paths.Reports = r.str(c.Paths.Reports, "paths", "reports")
	c.Paths.Logs = r.str(c.Paths.Logs, "paths", "logs")
	c.Paths.Cache = r.str(c.Paths.Cache, "paths", "cache")

	c.Model.Provider = r.str(c.Model.Provider, "model", "provider")
	c.Model.BaseURL = r.str(c.Model.BaseURL, "model", "base_url")
	c.Model.APIKey = r.str(c.Model.APIKey, "model", "api_key")
	c.Model.Name = r.str(c.Model.Name, "model", "name")
	c.Model.Temperature = r.float(c.Model.Temperature, "model", "temperature")
	c.Model.MaxTokens = r.int(c.Model.MaxTokens, "model", "max_tokens")
	c.Model.TimeoutSec = r.int(c.Model.TimeoutSec, "model", "timeout_sec")
	c.Model.Retry = r.int(c.Model.Retry, "model", "retry")
	c.Model.Concurrency = r.int(c.Model.Concurrency, "model", "concurrency")

	c.Context.MaxTokens = r.int(c.Context.MaxTokens, "context", "max_tokens")
	c.Context.ReserveOutput = r.int(c.Context.ReserveOutput, "context", "reserve_output")
	c.Context.CharsPerToken = r.float(c.Context.CharsPerToken, "context", "chars_per_token")
	c.Context.ChunkOverlap = r.int(c.Context.ChunkOverlap, "context", "chunk_overlap")
	c.Context.MergeSmallFiles = r.bool(c.Context.MergeSmallFiles, "context", "merge_small_files")

	c.Review.Rounds = r.int(c.Review.Rounds, "review", "rounds")
	c.Review.MinWordsCN = r.int(c.Review.MinWordsCN, "review", "min_words_cn")
	if v := r.strList("review", "indicators"); len(v) > 0 {
		c.Review.Indicators = v
	}
	c.Review.FocusYears = r.int(c.Review.FocusYears, "review", "focus_years")
	c.Review.SkipMapPhase = r.bool(c.Review.SkipMapPhase, "review", "skip_map_phase")
	c.Review.TemperatureDecay = r.float(c.Review.TemperatureDecay, "review", "temperature_decay")
	if v := r.strList("review", "round_themes"); len(v) > 0 {
		c.Review.RoundThemes = v
	}

	c.Fetch.Enabled = r.bool(c.Fetch.Enabled, "fetch", "enabled")
	if v := r.strList("fetch", "sources"); len(v) > 0 {
		c.Fetch.Sources = v
	}
	c.Fetch.FOMCFrom = r.int(c.Fetch.FOMCFrom, "fetch", "fomc_from")
	c.Fetch.ProxyURL = r.str(c.Fetch.ProxyURL, "fetch", "proxy_url")
	if v := r.strList("fetch", "klines", "symbols"); len(v) > 0 {
		c.Fetch.Klines.Symbols = v
	}
	c.Fetch.Klines.Interval = r.str(c.Fetch.Klines.Interval, "fetch", "klines", "interval")
	c.Fetch.Klines.Limit = r.int(c.Fetch.Klines.Limit, "fetch", "klines", "limit")
	c.Fetch.FearGreed.Limit = r.int(c.Fetch.FearGreed.Limit, "fetch", "feargreed", "limit")
	if v := r.strList("fetch", "coingecko", "coins"); len(v) > 0 {
		c.Fetch.CoinGecko.Coins = v
	}
	c.Fetch.CoinGecko.Days = r.int(c.Fetch.CoinGecko.Days, "fetch", "coingecko", "days")
	c.Fetch.VIX.Days = r.int(c.Fetch.VIX.Days, "fetch", "vix", "days")

	c.Git.Enabled = r.bool(c.Git.Enabled, "git", "enabled")
	c.Git.RemoteURL = r.str(c.Git.RemoteURL, "git", "remote_url")
	c.Git.Branch = r.str(c.Git.Branch, "git", "branch")
	c.Git.CommitMessage = r.str(c.Git.CommitMessage, "git", "commit_message")
	c.Git.UserName = r.str(c.Git.UserName, "git", "user_name")
	c.Git.UserEmail = r.str(c.Git.UserEmail, "git", "user_email")
	c.Git.AutoPush = r.bool(c.Git.AutoPush, "git", "auto_push")

	c.Log.Level = r.str(c.Log.Level, "log", "level")
	c.Log.DumpRequest = r.bool(c.Log.DumpRequest, "log", "dump_request")
	c.Log.DumpResponse = r.bool(c.Log.DumpResponse, "log", "dump_response")
	c.Log.MaxDumpChars = r.int(c.Log.MaxDumpChars, "log", "max_dump_chars")
	c.Log.ConsoleColor = r.bool(c.Log.ConsoleColor, "log", "console_color")
	c.Log.KeepDays = r.int(c.Log.KeepDays, "log", "keep_days")

	c.Report.Format = r.str(c.Report.Format, "report", "format")
}

// 环境变量优先级高于配置文件，方便 CI 里注入密钥而不落盘。
func (c *Config) ApplyEnv() {
	if v := os.Getenv("MACRO_API_KEY"); v != "" {
		c.Model.APIKey = v
	}
	if v := os.Getenv("MACRO_BASE_URL"); v != "" {
		c.Model.BaseURL = v
	}
	if v := os.Getenv("MACRO_MODEL"); v != "" {
		c.Model.Name = v
	}
	if v := os.Getenv("MACRO_GIT_REMOTE"); v != "" {
		c.Git.RemoteURL = v
	}
}

func (c *Config) normalize() error {
	if c.Context.CharsPerToken <= 0 {
		c.Context.CharsPerToken = 1.6
	}
	if c.Context.MaxTokens <= 0 {
		return fmt.Errorf("context.max_tokens 必须大于 0")
	}
	if c.Context.ReserveOutput >= c.Context.MaxTokens {
		return fmt.Errorf("context.reserve_output(%d) 不能大于等于 max_tokens(%d)，那样没有空间放输入了",
			c.Context.ReserveOutput, c.Context.MaxTokens)
	}
	if c.Review.Rounds <= 0 {
		c.Review.Rounds = 1
	}
	if c.Review.Rounds > 20 {
		return fmt.Errorf("review.rounds=%d 太多了，超过 20 轮基本是在烧钱，请确认后调小", c.Review.Rounds)
	}
	if c.Model.Concurrency <= 0 {
		c.Model.Concurrency = 1
	}
	if c.Model.Retry < 0 {
		c.Model.Retry = 0
	}
	if c.Model.TimeoutSec <= 0 {
		c.Model.TimeoutSec = 600
	}
	c.Model.BaseURL = strings.TrimRight(c.Model.BaseURL, "/")
	if c.Git.Branch == "" {
		c.Git.Branch = "main"
	}
	if c.Report.Format == "" {
		c.Report.Format = "markdown"
	}
	switch c.Report.Format {
	case "markdown", "json", "html", "all":
	default:
		return fmt.Errorf("report.format 只支持 markdown/json/html/all，不能是 %q", c.Report.Format)
	}
	if c.Review.TemperatureDecay < 0 || c.Review.TemperatureDecay >= 1 {
		return fmt.Errorf("review.temperature_decay 得在 0~1 之间（不含1），当前是 %.2f。设 0 表示不衰减", c.Review.TemperatureDecay)
	}
	if c.Fetch.FearGreed.Limit <= 0 {
		c.Fetch.FearGreed.Limit = 365
	}
	if c.Fetch.CoinGecko.Days <= 0 {
		c.Fetch.CoinGecko.Days = 365
	}
	if len(c.Fetch.CoinGecko.Coins) == 0 {
		c.Fetch.CoinGecko.Coins = []string{"bitcoin", "ethereum"}
	}
	if c.Fetch.VIX.Days <= 0 {
		c.Fetch.VIX.Days = 500
	}
	return nil
}

// AbsPaths 把配置里的相对路径按 base 展开成绝对路径。
func (c *Config) AbsPaths(base string) {
	mk := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	c.Paths.Materials = mk(c.Paths.Materials)
	c.Paths.Reports = mk(c.Paths.Reports)
	c.Paths.Logs = mk(c.Paths.Logs)
	c.Paths.Cache = mk(c.Paths.Cache)
}

// InputBudgetTokens 一次请求最多能塞多少输入 token。
func (c *Config) InputBudgetTokens() int {
	return c.Context.MaxTokens - c.Context.ReserveOutput
}

// InputBudgetChars 换算成字符数。中英文混排时 CharsPerToken 取 1.6 比较接近实测。
func (c *Config) InputBudgetChars() int {
	return int(float64(c.InputBudgetTokens()) * c.Context.CharsPerToken)
}

// MockMode 没配 key 就走本地模拟引擎，不发网络请求也能跑完整流程。
func (c *Config) MockMode() bool {
	return strings.TrimSpace(c.Model.APIKey) == ""
}
