#!/usr/bin/env bash
# 一键跑完：检查环境 → 编译 → 初始化 → 采集 → 复盘 → 推送
set -euo pipefail

cd "$(dirname "$0")"

BIN="./macro-review"
CONFIG="config.yaml"
ARGS=()

usage() {
    cat <<'EOF'
用法: ./run.sh [选项]

  --fetch          只抓公开数据，不做复盘
  --check          只自检，不调模型不花钱
  --no-git         跳过 git 提交推送
  --rounds N       覆盖配置里的轮次
  --config FILE    指定配置文件
  -h, --help       显示这个帮助

不带参数就是完整流程。
EOF
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        --fetch)   ARGS+=("-fetch"); shift ;;
        --check)   ARGS+=("-check"); shift ;;
        --no-git)  ARGS+=("-no-git"); shift ;;
        --rounds)  ARGS+=("-rounds" "$2"); shift 2 ;;
        --config)  CONFIG="$2"; shift 2 ;;
        -h|--help) usage; exit 0 ;;
        *) echo "不认识的参数: $1"; usage; exit 1 ;;
    esac
done

echo "==> 检查 Go"
if ! command -v go >/dev/null 2>&1; then
    cat <<'EOF'
没找到 Go。装一下：

  macOS:   brew install go
  Ubuntu:  sudo apt install golang-go
  其他:    https://go.dev/dl/

装完重开终端再跑本脚本。
EOF
    exit 1
fi
echo "    $(go version)"

echo "==> 检查 git"
if ! command -v git >/dev/null 2>&1; then
    echo "    没找到 git，自动推送会用不了（复盘本身不受影响）"
else
    echo "    $(git --version)"
fi

# 本项目零第三方依赖，标准库就够。这一步只是把 go.sum 之类的对一下。
echo "==> 整理依赖"
go mod tidy

echo "==> 编译"
go build -o "$BIN" ./cmd/macro-review
echo "    产物: $BIN"

if [[ ! -f "$CONFIG" ]]; then
    echo "==> 首次运行，生成目录和配置"
    "$BIN" -init -config "$CONFIG"
    echo ""
    echo "配置文件已生成: $CONFIG"
    echo "填上 model.api_key 和 git.remote_url 之后再跑一次本脚本。"
    echo "想先看看效果的话，现在直接再跑一次也行，会走本地模拟引擎。"
    exit 0
fi

echo "==> 跑测试"
go test ./... > /dev/null
echo "    全部通过"

echo "==> 开始执行"
echo ""
"$BIN" -config "$CONFIG" "${ARGS[@]+"${ARGS[@]}"}"
