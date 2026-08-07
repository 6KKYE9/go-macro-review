package gitx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Repo struct {
	dir    string
	gitBin string
	logf   func(string, ...any)
}

func Open(dir string, logf func(string, ...any)) (*Repo, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := findGit()
	if err != nil {
		return nil, err
	}
	return &Repo{dir: dir, gitBin: bin, logf: logf}, nil
}

func findGit() (string, error) {
	if p, err := exec.LookPath("git"); err == nil {
		return p, nil
	}
	// Windows 上 git 经常不在 PATH 里，挨个试常见安装位置
	candidates := []string{
		`C:\Program Files\Git\bin\git.exe`,
		`C:\Program Files (x86)\Git\bin\git.exe`,
		`/usr/bin/git`,
		`/usr/local/bin/git`,
		`/opt/homebrew/bin/git`,
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("找不到 git，请先安装并确保它在 PATH 里")
}

func (r *Repo) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, r.gitBin, args...)
	cmd.Dir = r.dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// 别让 git 弹图形化密码框，卡在那儿没人管
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	)
	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	errOut := strings.TrimSpace(stderr.String())
	if err != nil {
		if errOut != "" {
			return out, fmt.Errorf("git %s 失败: %s", strings.Join(args, " "), errOut)
		}
		return out, fmt.Errorf("git %s 失败: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func (r *Repo) IsRepo(ctx context.Context) bool {
	out, err := r.run(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

func (r *Repo) Init(ctx context.Context, branch string) error {
	if _, err := r.run(ctx, "init"); err != nil {
		return err
	}
	// git init 默认是 master，跟 Gitee 默认分支对不上，直接改掉
	if _, err := r.run(ctx, "checkout", "-B", branch); err != nil {
		return err
	}
	r.logf("已初始化仓库，当前分支 %s", branch)
	return nil
}

func (r *Repo) SetIdentity(ctx context.Context, name, email string) error {
	if name != "" {
		if _, err := r.run(ctx, "config", "user.name", name); err != nil {
			return err
		}
	}
	if email != "" {
		if _, err := r.run(ctx, "config", "user.email", email); err != nil {
			return err
		}
	}
	return nil
}

// EnsureRemote 设置 origin。已存在就更新地址。
func (r *Repo) EnsureRemote(ctx context.Context, url string) error {
	if url == "" {
		return fmt.Errorf("没配置 git.remote_url")
	}
	existing, err := r.run(ctx, "remote", "get-url", "origin")
	if err == nil {
		if existing == url {
			return nil
		}
		r.logf("origin 地址变更：%s → %s", maskURL(existing), maskURL(url))
		_, err = r.run(ctx, "remote", "set-url", "origin", url)
		return err
	}
	_, err = r.run(ctx, "remote", "add", "origin", url)
	if err == nil {
		r.logf("已添加 origin: %s", maskURL(url))
	}
	return err
}

// maskURL 日志里别把 URL 内联的 token 打出来。
var reToken = regexp.MustCompile(`(https?://)([^:/@]+):([^@]+)@`)

func maskURL(u string) string {
	return reToken.ReplaceAllString(u, "$1$2:****@")
}

func (r *Repo) HasChanges(ctx context.Context) (bool, error) {
	out, err := r.run(ctx, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func (r *Repo) Status(ctx context.Context) (string, error) {
	return r.run(ctx, "status", "--short")
}

func (r *Repo) Add(ctx context.Context) error {
	_, err := r.run(ctx, "add", ".")
	return err
}

// Commit 用临时文件传消息。中文和以 - 开头的内容用 -m 会被当命令行参数解析。
func (r *Repo) Commit(ctx context.Context, message string) error {
	f, err := os.CreateTemp("", "commitmsg-*.txt")
	if err != nil {
		return fmt.Errorf("创建提交消息临时文件失败: %w", err)
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)

	if _, err := f.WriteString(message); err != nil {
		f.Close()
		return err
	}
	f.Close()

	_, err = r.run(ctx, "commit", "-F", tmpPath)
	return err
}

func (r *Repo) Push(ctx context.Context, branch string) error {
	_, err := r.run(ctx, "push", "-u", "origin", branch)
	return err
}

// CurrentBranch 取当前分支名。
// 空仓库（一次 commit 都没有）时 rev-parse HEAD 会失败，
// 这时候得改用 symbolic-ref 读 HEAD 指向哪，那个在没提交时也有值。
func (r *Repo) CurrentBranch(ctx context.Context) (string, error) {
	if out, err := r.run(ctx, "symbolic-ref", "--short", "HEAD"); err == nil && out != "" {
		return out, nil
	}
	return r.run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
}

func (r *Repo) LastCommit(ctx context.Context) (string, error) {
	return r.run(ctx, "log", "-1", "--pretty=format:%h %s")
}

type SyncOptions struct {
	RemoteURL string
	Branch    string
	Message   string
	UserName  string
	UserEmail string
	Push      bool
}

// Sync 一条龙：init（如需要）→ 设置身份和 remote → add → commit → push。
func (r *Repo) Sync(ctx context.Context, o SyncOptions) error {
	if !r.IsRepo(ctx) {
		if err := r.Init(ctx, o.Branch); err != nil {
			return err
		}
	}
	if err := r.SetIdentity(ctx, o.UserName, o.UserEmail); err != nil {
		return err
	}

	changed, err := r.HasChanges(ctx)
	if err != nil {
		return err
	}
	if !changed {
		r.logf("工作区没有改动，跳过提交")
	} else {
		st, _ := r.Status(ctx)
		r.logf("待提交改动:\n%s", st)

		if err := r.Add(ctx); err != nil {
			return err
		}
		msg := o.Message
		if msg == "" {
			msg = "自动提交"
		}
		msg = fmt.Sprintf("%s\n\n提交时间: %s", msg, time.Now().Format("2006-01-02 15:04:05"))
		if err := r.Commit(ctx, msg); err != nil {
			return err
		}
		if last, err := r.LastCommit(ctx); err == nil {
			r.logf("已提交: %s", last)
		}
	}

	if !o.Push {
		r.logf("配置里关掉了自动推送，到此为止")
		return nil
	}
	if err := r.EnsureRemote(ctx, o.RemoteURL); err != nil {
		return err
	}

	branch, err := r.CurrentBranch(ctx)
	if err != nil || branch == "HEAD" {
		branch = o.Branch
	}
	r.logf("推送到 origin/%s ...", branch)
	if err := r.Push(ctx, branch); err != nil {
		return fmt.Errorf("推送失败（检查一下 SSH key 或访问令牌是否配好）: %w", err)
	}
	r.logf("推送成功")
	return nil
}

// WriteGitignore 仓库里没有 .gitignore 就补一个，
// 避免把日志、报告、密钥、编译产物一股脑传上去。
func WriteGitignore(dir string) error {
	p := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	content := `*.exe
*.test
*.out
logs/
reports/
materials/
.cache/
config.yaml
!config.example.yaml
`
	return os.WriteFile(p, []byte(content), 0o644)
}
