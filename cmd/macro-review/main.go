package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"go-macro-review/internal/chunker"
	"go-macro-review/internal/config"
	"go-macro-review/internal/fetcher"
	"go-macro-review/internal/gitx"
	"go-macro-review/internal/llm"
	"go-macro-review/internal/loader"
	"go-macro-review/internal/logx"
	"go-macro-review/internal/report"
	"go-macro-review/internal/review"
)

const version = "1.0.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "\n出错了: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		cfgPath = flag.String("config", "config.yaml", "配置文件路径")
		doInit  = flag.Bool("init", false, "生成目录结构和配置模板后退出")
		doFetch = flag.Bool("fetch", false, "只跑数据采集，不做复盘")
		doCheck = flag.Bool("check", false, "只做环境和素材自检，不调模型")
		noGit   = flag.Bool("no-git", false, "本次跳过 git 提交推送")
		rounds  = flag.Int("rounds", 0, "覆盖配置里的轮次数")
		showVer = flag.Bool("version", false, "显示版本")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("go-macro-review %s\n", version)
		return nil
	}

	wd, err := os.Getwd()
	if err != nil {
		return err
	}

	if *doInit {
		return initProject(wd, *cfgPath)
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	cfg.ApplyEnv()
	cfg.AbsPaths(wd)
	if *rounds > 0 {
		cfg.Review.Rounds = *rounds
	}

	for _, d := range []string{cfg.Paths.Materials, cfg.Paths.Reports, cfg.Paths.Logs, cfg.Paths.Cache} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("创建目录 %s 失败: %w", d, err)
		}
	}

	log, err := logx.New(logx.Options{
		Dir:          cfg.Paths.Logs,
		Level:        cfg.Log.Level,
		Color:        cfg.Log.ConsoleColor,
		MaxDumpChars: cfg.Log.MaxDumpChars,
		KeepDays:     cfg.Log.KeepDays,
	})
	if err != nil {
		return err
	}
	defer log.Close()

	started := time.Now()
	log.Section("go-macro-review " + version + " 启动")
	log.Infof("工作目录: %s", wd)
	log.Infof("配置文件: %s", *cfgPath)
	log.Infof("素材目录: %s", cfg.Paths.Materials)

	// Ctrl+C 时优雅收尾，别把日志文件写坏
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Warnf("收到中断信号，正在收尾...")
		cancel()
	}()

	if *doFetch || cfg.Fetch.Enabled {
		if err := runFetch(ctx, cfg, log); err != nil {
			log.Warnf("采集阶段有问题: %v", err)
		}
		if *doFetch {
			log.Infof("采集完成，按 -fetch 模式退出")
			return nil
		}
	}

	log.Section("加载素材")
	ld := loader.New(cfg.Paths.Materials, 8, log.Debugf)
	docs, stats, err := ld.Load()
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		return fmt.Errorf("素材目录 %s 里没有可读文件。先跑 -fetch 抓公开数据，或者把研报丢进去", cfg.Paths.Materials)
	}
	log.Infof("读入 %d 份文档，合计 %s 字符（%s）",
		stats.Files, comma(stats.TotalChars), humanBytes(stats.TotalBytes))
	for cat, n := range stats.ByCategory {
		log.Infof("  类目 %s: %d 份", cat, n)
	}
	if len(stats.Skipped) > 0 {
		log.Warnf("跳过 %d 个文件（详见报告）", len(stats.Skipped))
		for i, s := range stats.Skipped {
			if i >= 10 {
				log.Debugf("  ...另有 %d 个", len(stats.Skipped)-10)
				break
			}
			log.Debugf("  跳过: %s", s)
		}
	}

	log.Section("编排上下文")
	budget := cfg.InputBudgetChars()
	log.Infof("单次输入预算：%s token / 约 %s 字符", comma(cfg.InputBudgetTokens()), comma(budget))
	planner := chunker.NewPlanner(budget, cfg.Context.CharsPerToken, cfg.Context.ChunkOverlap)
	chunks, err := planner.Plan(docs)
	if err != nil {
		return err
	}
	log.Infof("%s", chunker.Summary(chunks))

	// 素材一个包就装得下时，分批精读纯属多花一次钱
	if len(chunks) == 1 && !cfg.Review.SkipMapPhase {
		log.Infof("素材只编成 1 个包，自动跳过分批精读阶段")
		cfg.Review.SkipMapPhase = true
	}

	estimate := estimateCost(cfg, chunks)
	log.Infof("预估本次消耗：%s", estimate)

	if *doCheck {
		log.Section("自检模式，到此为止")
		log.Infof("素材、配置、编排都没问题，去掉 -check 即可正式运行")
		return nil
	}

	clientOpts := llm.Options{
		BaseURL:     cfg.Model.BaseURL,
		APIKey:      cfg.Model.APIKey,
		Model:       cfg.Model.Name,
		Temperature: cfg.Model.Temperature,
		MaxTokens:   cfg.Model.MaxTokens,
		Timeout:     time.Duration(cfg.Model.TimeoutSec) * time.Second,
		Retry:       cfg.Model.Retry,
		ProxyURL:    cfg.Fetch.ProxyURL,
	}
	client := llm.New(clientOpts)
	if cfg.MockMode() {
		log.Warnf("没检测到 API key，走本地模拟引擎。流程会完整跑通，但不会有真实分析结论。")
		log.Warnf("要出真报告，在 %s 里填 model.api_key，或设环境变量 MACRO_API_KEY", *cfgPath)
	} else {
		log.Infof("模型: %s @ %s", cfg.Model.Name, cfg.Model.BaseURL)
		if cfg.Review.TemperatureDecay > 0 {
			log.Infof("温度衰减：每轮降低 %.0f%%，最终不低于 0.1", cfg.Review.TemperatureDecay*100)
		}
	}

	engine := review.NewEngine(cfg, client, clientOpts, log)
	result, err := engine.Run(ctx, chunks)
	if err != nil {
		return err
	}

	log.Section("输出报告")
	files, err := report.Write(cfg.Paths.Reports, report.Meta{
		ProjectName: cfg.Project.Name,
		Model:       client.Name(),
		StartedAt:   started,
		Stats:       stats,
		Chunks:      chunks,
		Result:      result,
	}, cfg.Report.Format)
	if err != nil {
		return err
	}
	for _, f := range files {
		log.Infof("已生成: %s", f)
	}

	log.Section("运行汇总")
	log.Infof("素材 %d 份 / %s 字符", stats.Files, comma(stats.TotalChars))
	log.Infof("调用 %d 次，累计 %s token", result.TotalCalls, comma(result.TotalTokens))
	log.Infof("完成 %d 轮推理", len(result.Rounds))
	log.Infof("总耗时 %s", time.Since(started).Truncate(time.Second))

	if *noGit || !cfg.Git.Enabled {
		log.Infof("已跳过 git 推送")
		return nil
	}

	log.Section("提交推送")
	if err := runGit(ctx, wd, cfg, log, result); err != nil {
		// 推送失败不该让整次运行判定为失败，报告都已经落盘了
		log.Errorf("推送失败: %v", err)
		log.Warnf("报告已保存在本地，处理完 git 问题后手动推一次即可")
		return nil
	}
	return nil
}

func runFetch(ctx context.Context, cfg *config.Config, log *logx.Logger) error {
	log.Section("采集公开数据")
	f := fetcher.New(cfg.Paths.Materials, cfg.Fetch.ProxyURL, log.Infof)
	reports := f.Run(ctx, fetcher.RunOptions{
		Sources:        cfg.Fetch.Sources,
		FOMCFrom:       cfg.Fetch.FOMCFrom,
		KlineSymbols:   cfg.Fetch.Klines.Symbols,
		KlineInterval:  cfg.Fetch.Klines.Interval,
		KlineLimit:     cfg.Fetch.Klines.Limit,
		FearGreedLimit: cfg.Fetch.FearGreed.Limit,
		CoinGeckoCoins: cfg.Fetch.CoinGecko.Coins,
		CoinGeckoDays:  cfg.Fetch.CoinGecko.Days,
		VIXDays:        cfg.Fetch.VIX.Days,
	})
	var failed int
	for _, r := range reports {
		if r.Err != nil {
			log.Warnf("[%s] 失败: %v", r.Source, r.Err)
			failed++
			continue
		}
		log.Infof("[%s] 新增 %d 个文件，%s", r.Source, r.Files, humanBytes(r.Bytes))
	}
	if failed == len(reports) && failed > 0 {
		return fmt.Errorf("所有数据源都没抓到")
	}
	return nil
}

func runGit(ctx context.Context, dir string, cfg *config.Config, log *logx.Logger, res *review.Result) error {
	repo, err := gitx.Open(dir, log.Infof)
	if err != nil {
		return err
	}
	if err := gitx.WriteGitignore(dir); err != nil {
		log.Warnf("写 .gitignore 失败: %v", err)
	}

	msg := cfg.Git.CommitMessage
	msg = fmt.Sprintf("%s\n\n本次运行：%d 轮推理，%d 次调用，累计 %s token",
		msg, len(res.Rounds), res.TotalCalls, comma(res.TotalTokens))

	return repo.Sync(ctx, gitx.SyncOptions{
		RemoteURL: cfg.Git.RemoteURL,
		Branch:    cfg.Git.Branch,
		Message:   msg,
		UserName:  cfg.Git.UserName,
		UserEmail: cfg.Git.UserEmail,
		Push:      cfg.Git.AutoPush,
	})
}

// estimateCost 粗略估个账，跑之前心里有数。
func estimateCost(cfg *config.Config, chunks []chunker.Chunk) string {
	var mapIn int
	for _, c := range chunks {
		mapIn += c.Tokens
	}
	mapOut := len(chunks) * 2000

	// 汇总轮输入 = 各批精读结果；后续每轮都带着全部历史
	reduceIn := mapOut + 1000
	total := mapIn + mapOut + reduceIn + 3000

	ctxSize := reduceIn + 3000
	for r := 2; r <= cfg.Review.Rounds; r++ {
		if ctxSize > cfg.InputBudgetTokens() {
			ctxSize = cfg.InputBudgetTokens()
		}
		total += ctxSize + 4000
		ctxSize += 4000
	}

	return fmt.Sprintf("约 %s token（含 %d 个素材包精读 + %d 轮推理，实际以接口返回为准）",
		comma(total), len(chunks), cfg.Review.Rounds)
}

func initProject(wd, cfgPath string) error {
	dirs := []string{
		"materials",
		filepath.Join("materials", "fomc"),
		filepath.Join("materials", "treasury"),
		filepath.Join("materials", "klines"),
		filepath.Join("materials", "columns"),
		filepath.Join("materials", "funding"),
		filepath.Join("materials", "onchain"),
		filepath.Join("materials", "stablecoin"),
		filepath.Join("materials", "regulation"),
		filepath.Join("materials", "feargreed"),
		filepath.Join("materials", "coingecko"),
		filepath.Join("materials", "vix"),
		"reports",
		"logs",
		".cache",
	}
	for _, d := range dirs {
		p := filepath.Join(wd, d)
		if err := os.MkdirAll(p, 0o755); err != nil {
			return fmt.Errorf("创建 %s 失败: %w", p, err)
		}
		fmt.Printf("  目录 %s\n", d)
	}

	if err := writeIfAbsent(filepath.Join(wd, cfgPath), configTemplate); err != nil {
		return err
	}
	fmt.Printf("  配置 %s\n", cfgPath)

	if err := writeIfAbsent(filepath.Join(wd, "config.example.yaml"), configTemplate); err != nil {
		return err
	}

	for name, content := range materialGuides {
		p := filepath.Join(wd, "materials", name)
		if err := writeIfAbsent(p, content); err != nil {
			return err
		}
	}
	fmt.Println("  各素材子目录已放好说明文件")

	fmt.Println("\n初始化完成。接下来：")
	fmt.Println("  1. 打开 config.yaml 填上 model.api_key 和 git.remote_url")
	fmt.Println("  2. 把研报文档丢进 materials/ 对应子目录")
	fmt.Println("  3. 运行 ./run.sh（Windows 用 run.ps1）")
	fmt.Println("\n没有素材也可以先跑 -fetch 抓公开数据试试。")
	return nil
}

func writeIfAbsent(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func comma(n int) string {
	s := fmt.Sprintf("%d", n)
	var out []string
	for len(s) > 3 {
		out = append([]string{s[len(s)-3:]}, out...)
		s = s[:len(s)-3]
	}
	return strings.Join(append([]string{s}, out...), ",")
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
