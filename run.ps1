# 一键跑完：检查环境 → 编译 → 初始化 → 采集 → 复盘 → 推送
param(
    [switch]$Fetch,
    [switch]$Check,
    [switch]$NoGit,
    [int]$Rounds = 0,
    [string]$Config = "config.yaml",
    [switch]$Help
)

$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

if ($Help) {
    @"
用法: .\run.ps1 [选项]

  -Fetch          只抓公开数据，不做复盘
  -Check          只自检，不调模型不花钱
  -NoGit          跳过 git 提交推送
  -Rounds N       覆盖配置里的轮次
  -Config FILE    指定配置文件
  -Help           显示这个帮助

不带参数就是完整流程。
"@
    exit 0
}

function Find-Exe([string]$name, [string[]]$candidates) {
    $cmd = Get-Command $name -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    foreach ($c in $candidates) {
        if (Test-Path $c) { return $c }
    }
    return $null
}

Write-Host "==> 检查 Go" -ForegroundColor Cyan
$go = Find-Exe "go" @("C:\Program Files\Go\bin\go.exe", "$env:LOCALAPPDATA\Programs\Go\bin\go.exe")
if (-not $go) {
    Write-Host @"
没找到 Go。装一下：

  winget install GoLang.Go
  或者去 https://go.dev/dl/ 下安装包

装完重开 PowerShell 再跑本脚本。
"@ -ForegroundColor Red
    exit 1
}
Write-Host "    $(& $go version)"

Write-Host "==> 检查 git" -ForegroundColor Cyan
$git = Find-Exe "git" @("C:\Program Files\Git\bin\git.exe", "C:\Program Files (x86)\Git\bin\git.exe")
if (-not $git) {
    Write-Host "    没找到 git，自动推送会用不了（复盘本身不受影响）" -ForegroundColor Yellow
} else {
    Write-Host "    $(& $git --version)"
}

# 本项目零第三方依赖，标准库就够
Write-Host "==> 整理依赖" -ForegroundColor Cyan
& $go mod tidy

Write-Host "==> 编译" -ForegroundColor Cyan
& $go build -o macro-review.exe ./cmd/macro-review
if ($LASTEXITCODE -ne 0) { Write-Host "编译失败" -ForegroundColor Red; exit 1 }
Write-Host "    产物: macro-review.exe"

if (-not (Test-Path $Config)) {
    Write-Host "==> 首次运行，生成目录和配置" -ForegroundColor Cyan
    & .\macro-review.exe -init -config $Config
    Write-Host ""
    Write-Host "配置文件已生成: $Config" -ForegroundColor Green
    Write-Host "填上 model.api_key 和 git.remote_url 之后再跑一次本脚本。"
    Write-Host "想先看看效果的话，现在直接再跑一次也行，会走本地模拟引擎。"
    exit 0
}

Write-Host "==> 跑测试" -ForegroundColor Cyan
& $go test ./... | Out-Null
if ($LASTEXITCODE -ne 0) { Write-Host "测试没过，先修" -ForegroundColor Red; exit 1 }
Write-Host "    全部通过"

$argv = @("-config", $Config)
if ($Fetch)      { $argv += "-fetch" }
if ($Check)      { $argv += "-check" }
if ($NoGit)      { $argv += "-no-git" }
if ($Rounds -gt 0) { $argv += @("-rounds", $Rounds) }

Write-Host "==> 开始执行" -ForegroundColor Cyan
Write-Host ""
& .\macro-review.exe @argv
