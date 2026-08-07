package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newRepo(t *testing.T) (*Repo, string) {
	t.Helper()
	dir := t.TempDir()
	r, err := Open(dir, nil)
	if err != nil {
		t.Skipf("环境里没有 git，跳过: %v", err)
	}
	return r, dir
}

func TestMaskURLHidesToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"https://user:ghp_secret123@gitee.com/a/b.git",
			"https://user:****@gitee.com/a/b.git",
		},
		{
			// SSH 地址里的 @ 不是密码分隔符，不能被误改
			"git@gitee.com:user/repo.git",
			"git@gitee.com:user/repo.git",
		},
		{
			"https://gitee.com/user/repo.git",
			"https://gitee.com/user/repo.git",
		},
	}
	for _, c := range cases {
		if got := maskURL(c.in); got != c.want {
			t.Errorf("maskURL(%q) = %q，应为 %q", c.in, got, c.want)
		}
	}
}

func TestInitCreatesMainBranch(t *testing.T) {
	r, _ := newRepo(t)
	ctx := context.Background()

	if r.IsRepo(ctx) {
		t.Fatal("临时目录不该已经是仓库")
	}
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if !r.IsRepo(ctx) {
		t.Error("init 之后应该是仓库了")
	}
	// git init 默认是 master，跟 Gitee 对不上，必须改成 main
	br, err := r.CurrentBranch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if br != "main" {
		t.Errorf("分支应为 main，实际 %q", br)
	}
}

func TestCommitWithChineseAndDashMessage(t *testing.T) {
	r, dir := newRepo(t)
	ctx := context.Background()
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetIdentity(ctx, "测试", "t@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(ctx); err != nil {
		t.Fatal(err)
	}

	// 以 - 开头的行用 -m 传会被 git 当成命令行参数，这是踩过的坑
	msg := "自动提交：复盘完成\n\n-date 2026-08-08\n-amount 12345\n包含中文和特殊符号 !@#$%"
	if err := r.Commit(ctx, msg); err != nil {
		t.Fatalf("含 - 开头行和中文的消息应该能正常提交: %v", err)
	}
	last, err := r.LastCommit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, "自动提交") {
		t.Errorf("提交消息不对: %q", last)
	}
}

func TestHasChangesDetection(t *testing.T) {
	r, dir := newRepo(t)
	ctx := context.Background()
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	r.SetIdentity(ctx, "t", "t@e.com")

	changed, err := r.HasChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Error("空仓库不该有改动")
	}

	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("x"), 0o644)
	changed, err = r.HasChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Error("新增文件后应检测到改动")
	}
}

func TestSyncSkipsCommitWhenClean(t *testing.T) {
	r, dir := newRepo(t)
	ctx := context.Background()

	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)
	err := r.Sync(ctx, SyncOptions{
		Branch: "main", Message: "首次", UserName: "t", UserEmail: "t@e.com", Push: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := r.LastCommit(ctx)

	// 没有新改动时再跑一次，不该产生空提交
	if err := r.Sync(ctx, SyncOptions{
		Branch: "main", Message: "二次", UserName: "t", UserEmail: "t@e.com", Push: false,
	}); err != nil {
		t.Fatal(err)
	}
	second, _ := r.LastCommit(ctx)
	if first != second {
		t.Errorf("无改动时不该产生新提交: %q → %q", first, second)
	}
}

func TestEnsureRemoteAddAndUpdate(t *testing.T) {
	r, _ := newRepo(t)
	ctx := context.Background()
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}

	if err := r.EnsureRemote(ctx, "git@example.com:a/b.git"); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(ctx, "remote", "get-url", "origin")
	if err != nil || out != "git@example.com:a/b.git" {
		t.Errorf("remote 没加上: %q %v", out, err)
	}

	// 地址变了要能更新，不能报 remote already exists
	if err := r.EnsureRemote(ctx, "git@example.com:c/d.git"); err != nil {
		t.Fatalf("更新已有 remote 应该成功: %v", err)
	}
	out, _ = r.run(ctx, "remote", "get-url", "origin")
	if out != "git@example.com:c/d.git" {
		t.Errorf("remote 没更新: %q", out)
	}
}

func TestEnsureRemoteRejectsEmpty(t *testing.T) {
	r, _ := newRepo(t)
	ctx := context.Background()
	r.Init(ctx, "main")
	if err := r.EnsureRemote(ctx, ""); err == nil {
		t.Error("空 remote 地址应该报错提示去配置")
	}
}

func TestSyncInitsWhenNotRepo(t *testing.T) {
	r, dir := newRepo(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)

	// 目录还不是仓库，Sync 应该自动 init
	if err := r.Sync(ctx, SyncOptions{
		Branch: "main", Message: "初始提交", UserName: "t", UserEmail: "t@e.com", Push: false,
	}); err != nil {
		t.Fatal(err)
	}
	if !r.IsRepo(ctx) {
		t.Error("Sync 应该自动初始化仓库")
	}
	last, _ := r.LastCommit(ctx)
	if !strings.Contains(last, "初始提交") {
		t.Errorf("没提交成功: %q", last)
	}
}

func TestWriteGitignoreCreatesOnce(t *testing.T) {
	dir := t.TempDir()
	if err := WriteGitignore(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, ".gitignore")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// 这几项必须挡住：密钥、日志、编译产物
	for _, want := range []string{"config.yaml", "logs/", "*.exe", "reports/"} {
		if !strings.Contains(string(b), want) {
			t.Errorf(".gitignore 里缺少 %q", want)
		}
	}

	// 已存在的不能被覆盖，用户自己改过的规则要保住
	os.WriteFile(p, []byte("我自己写的规则\n"), 0o644)
	if err := WriteGitignore(dir); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(p)
	if string(b2) != "我自己写的规则\n" {
		t.Error("已有的 .gitignore 被覆盖了")
	}
}

func TestPushFailureIsDescriptive(t *testing.T) {
	r, dir := newRepo(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644)

	err := r.Sync(ctx, SyncOptions{
		RemoteURL: "https://invalid.example.invalid/a/b.git",
		Branch:    "main", Message: "测试", UserName: "t", UserEmail: "t@e.com",
		Push: true,
	})
	if err == nil {
		t.Fatal("推到无效地址应该失败")
	}
	// 报错要给出排查方向
	if !strings.Contains(err.Error(), "推送失败") {
		t.Errorf("错误提示不够明确: %v", err)
	}
}
