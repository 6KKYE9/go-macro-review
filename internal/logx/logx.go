package logx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return LevelDebug
	case "warn", "warning":
		return LevelWarn
	case "error":
		return LevelError
	default:
		return LevelInfo
	}
}

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelWarn:
		return "WARN "
	case LevelError:
		return "ERROR"
	default:
		return "INFO "
	}
}

// Logger 同时往控制台和当日日志文件写。
// 请求/响应这类大块内容单独存到 dumps 子目录，不塞主日志里，
// 不然一个几十万字的报文会把日志冲得没法看。
type Logger struct {
	mu      sync.Mutex
	level   Level
	console io.Writer
	file    *os.File
	dumpDir string
	color   bool
	started time.Time
	dumpSeq int
	maxDump int
}

type Options struct {
	Dir          string
	Level        string
	Color        bool
	MaxDumpChars int
	KeepDays     int
}

func New(opt Options) (*Logger, error) {
	if err := os.MkdirAll(opt.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败: %w", err)
	}
	day := time.Now().Format("2006-01-02")
	dumpDir := filepath.Join(opt.Dir, "dumps", day)
	if err := os.MkdirAll(dumpDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建报文目录失败: %w", err)
	}
	fp := filepath.Join(opt.Dir, day+".log")
	f, err := os.OpenFile(fp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件失败: %w", err)
	}
	l := &Logger{
		level:   ParseLevel(opt.Level),
		console: os.Stdout,
		file:    f,
		dumpDir: dumpDir,
		color:   opt.Color,
		started: time.Now(),
		maxDump: opt.MaxDumpChars,
	}
	if opt.KeepDays > 0 {
		l.cleanup(opt.Dir, opt.KeepDays)
	}
	return l, nil
}

func (l *Logger) Close() error {
	if l.file != nil {
		return l.file.Close()
	}
	return nil
}

func (l *Logger) write(lv Level, format string, args ...any) {
	if lv < l.level {
		return
	}
	msg := fmt.Sprintf(format, args...)
	now := time.Now()
	elapsed := now.Sub(l.started).Truncate(time.Millisecond)
	plain := fmt.Sprintf("[%s] [%s] [+%s] %s\n",
		now.Format("2006-01-02 15:04:05.000"), lv.String(), elapsed, msg)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_, _ = l.file.WriteString(plain)
	}
	if l.color {
		_, _ = fmt.Fprint(l.console, colorize(lv, plain))
	} else {
		_, _ = fmt.Fprint(l.console, plain)
	}
}

func colorize(lv Level, s string) string {
	var c string
	switch lv {
	case LevelDebug:
		c = "\033[90m"
	case LevelWarn:
		c = "\033[33m"
	case LevelError:
		c = "\033[31m"
	default:
		c = "\033[36m"
	}
	return c + s + "\033[0m"
}

func (l *Logger) Debugf(f string, a ...any) { l.write(LevelDebug, f, a...) }
func (l *Logger) Infof(f string, a ...any)  { l.write(LevelInfo, f, a...) }
func (l *Logger) Warnf(f string, a ...any)  { l.write(LevelWarn, f, a...) }
func (l *Logger) Errorf(f string, a ...any) { l.write(LevelError, f, a...) }

// Section 打个醒目的阶段分隔，方便翻长日志时定位。
func (l *Logger) Section(title string) {
	l.Infof("──────── %s ────────", title)
}

// Dump 把完整请求/响应落盘，返回文件路径记进主日志。
// maxDump 为 0 表示不截断，全存。
func (l *Logger) Dump(tag, content string) string {
	l.mu.Lock()
	l.dumpSeq++
	seq := l.dumpSeq
	l.mu.Unlock()

	body := content
	if l.maxDump > 0 && len([]rune(body)) > l.maxDump {
		r := []rune(body)
		body = string(r[:l.maxDump]) + fmt.Sprintf("\n\n...[已截断，原文共 %d 字符，如需完整内容请把 log.max_dump_chars 设为 0]", len(r))
	}
	name := fmt.Sprintf("%03d_%s_%s.txt", seq, time.Now().Format("150405"), sanitize(tag))
	fp := filepath.Join(l.dumpDir, name)
	if err := os.WriteFile(fp, []byte(body), 0o644); err != nil {
		l.Warnf("落盘报文失败 %s: %v", name, err)
		return ""
	}
	return fp
}

func sanitize(s string) string {
	repl := strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "-",
		"?", "-", "\"", "-", "<", "-", ">", "-", "|", "-", " ", "_")
	out := repl.Replace(s)
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

// cleanup 删掉超过保留期的日志和报文，免得跑久了塞满磁盘。
func (l *Logger) cleanup(dir string, keepDays int) {
	cutoff := time.Now().AddDate(0, 0, -keepDays)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".log") {
			day, err := time.Parse("2006-01-02", strings.TrimSuffix(e.Name(), ".log"))
			if err != nil || day.Before(cutoff) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}

	// dumps 子目录也是按日期命名的，一起清
	dumpsDir := filepath.Join(dir, "dumps")
	if entries, err := os.ReadDir(dumpsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			day, err := time.Parse("2006-01-02", e.Name())
			if err != nil || day.Before(cutoff) {
				_ = os.RemoveAll(filepath.Join(dumpsDir, e.Name()))
			}
		}
	}
}

func (l *Logger) Elapsed() time.Duration {
	return time.Since(l.started)
}
