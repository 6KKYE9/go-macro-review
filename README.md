# go-macro-review

超大文本批量财经复盘工具。把研报、会议纪要、K 线数据丢进一个目录，一条命令跑完多轮深度分析，出报告，自动推送到远端仓库。

零第三方依赖，只用 Go 标准库。

## 它能做什么

- 递归扫描素材目录，读 txt / md / csv / json / html / pdf，内容一字不改地保留
- 按上下文预算自动编排素材，超长文档切片时带重叠，不丢内容
- 分批精读 + 汇总 + 多轮迭代深化，每轮换一个分析角度
- 每轮的完整请求报文、返回内容、token 消耗、耗时全部落盘
- 跑完自动 git add / commit / push

## 先说清楚三件事

**1. 关于"单次消耗几千万 token"**

做不到，也不该做。模型的上下文窗口是硬上限（主流 20 万～100 万 token），把上千份文档拼成一个超长字符串一次性发出去，超过窗口的瞬间接口就返回 400，不是慢，是根本发不出去。要求"每轮累加全部历史"更是会在第二轮直接溢出。

本项目的做法是 **Map-Reduce 分层**：素材分批精读 → 汇总 → 在汇总层做多轮迭代。信息不丢，成本可控，而且真的能跑完。

**2. 关于自动抓数据**

程序内置的采集器只接**公开免费、无需密钥**的三个源：美联储会议纪要、美国财政部收益率曲线、币安 K 线。

金十/金投的专栏、链上巨鲸数据、交易所费率明细，要么需要付费订阅，要么有反爬和版权限制，程序不去硬抓。这些类目下有说明文件，写了去哪弄、导出成什么格式。

**3. 关于不填 API key**

不填也能跑。会走本地统计引擎，做真实的文本计量（关键词命中、日期分布、高频词），但**不会编造任何行情观点**——那样等于给你一份假报告。想要真实分析，填上 key 重跑即可。

## 快速开始

```bash
git clone <仓库地址>
cd go-macro-review

# Linux / macOS
chmod +x run.sh && ./run.sh

# Windows
.\run.ps1
```

首次运行会自动建好目录、生成 `config.yaml` 然后退出。

编辑 `config.yaml`，至少填这两项：

```yaml
model:
  api_key: "你的密钥"          # 留空则走本地模拟

git:
  remote_url: "git@gitee.com:你的用户名/go-macro-review.git"
```

然后把研报丢进 `materials/` 对应子目录，再跑一次 `./run.sh` 就行。

没有素材的话，先跑 `./run.sh --fetch` 抓点公开数据试试。

## 目录结构

```
materials/          素材，程序递归扫描这里
  fomc/             美联储会议纪要
  treasury/         美债收益率
  klines/           K线 CSV
  columns/          宏观专栏
  funding/          费率数据
  onchain/          链上数据
  stablecoin/       稳定币报告
  regulation/       法案原文
reports/            报告输出，按运行时间分目录
logs/               日志，按日期分文件
  dumps/            完整请求/响应报文
```

素材放哪个子目录只影响分类，不影响能不能读。自己新建子目录也行，目录名就是类目名。

## 命令

```bash
./run.sh                 # 完整流程
./run.sh --check         # 只自检，不调模型不花钱
./run.sh --fetch         # 只抓公开数据
./run.sh --no-git        # 跳过推送
./run.sh --rounds 3      # 临时改轮次
```

直接用二进制也行：

```bash
./macro-review -config config.yaml -check
./macro-review -init          # 重新生成目录和配置
./macro-review -version
```

## 配置说明

只列关键项，完整注释在 `config.example.yaml` 里。

### 模型

```yaml
model:
  base_url: https://api.deepseek.com/v1
  api_key: ""
  name: deepseek-chat
  max_tokens: 8192      # 单次输出上限
  concurrency: 3        # 精读阶段的并发，太高会被限流
```

任何 OpenAI 兼容接口都能用：

| 服务 | base_url | 模型名 |
|------|----------|--------|
| DeepSeek | `https://api.deepseek.com/v1` | `deepseek-chat` |
| 月之暗面 | `https://api.moonshot.cn/v1` | `moonshot-v1-128k` |
| 通义千问 | `https://dashscope.aliyuncs.com/compatible-mode/v1` | `qwen-max` |
| OpenAI | `https://api.openai.com/v1` | `gpt-4o` |

密钥也可以用环境变量，优先级高于配置文件：

```bash
export MACRO_API_KEY="你的密钥"
```

### 上下文预算

```yaml
context:
  max_tokens: 128000      # 你用的模型的窗口大小
  reserve_output: 8192    # 给输出留的空间
  chars_per_token: 1.6    # 中英混排的经验值
```

`max_tokens` 一定要按实际模型改。填大了会在调用时报错，填小了浪费能力。

轮次累加导致上下文超预算时，程序会自动把早期轮次压成摘要，保留 system 和最近两轮原文，而不是直接报错退出。

### 轮次

```yaml
review:
  rounds: 5
  min_words_cn: 10000
```

五轮各有分工：

1. 全局复盘 —— 建立基础图景
2. 数据校验与结论证伪 —— 回原文找证据，主动找反例
3. 跨市场传导机制 —— 拆解政策到资产的传导链
4. 量化规律提炼 —— 把规律变成可验证的数字表述
5. 综合结论与前瞻框架 —— 整合 + 情景推演 + 说清局限

轮次上限 20，超过会被配置校验拦下来。

### Git

```yaml
git:
  enabled: true
  remote_url: "git@gitee.com:用户名/仓库.git"
  branch: main
  auto_push: true
```

推送失败不会让整次运行判定为失败——报告已经落盘了，处理完 git 问题手动推一次就行。

日志里的 remote 地址会自动把内联 token 打码。

## 成本估算

跑之前程序会打印预估 token。实际花费按你选的模型算。

以 DeepSeek 为例，100 份文档（约 200 万字符）大致：

- 分批精读：约 20 个包 × 6 万 token ≈ 120 万
- 五轮迭代：约 40 万
- 合计约 160 万 token，几块钱

换成 GPT-4o 同样的量大概两三百元。先用 `--check` 看预估，心里有数再跑。

## 常见问题

**报错 "上下文超出模型窗口"**

`context.max_tokens` 填得比模型实际窗口大了，改小。

**素材读进来是乱码**

文件是 GBK 编码。零依赖下没法完整解码 GBK，用编辑器另存为 UTF-8 即可。

**PDF 读不出来**

扫描件（纯图片）或用了嵌入式 CID 字体的 PDF 抽不出文本，程序会明确报错。先用 OCR 转成 txt 再放进来。

**抓不到币安 K 线**

国内网络访问币安通常需要代理：

```yaml
fetch:
  proxy_url: "http://127.0.0.1:7890"
```

**推送失败**

SSH 方式先确认 key 配好了：

```bash
ssh -T git@gitee.com
```

HTTPS 方式建议用访问令牌而不是密码。

## 开发

```bash
go build ./...
go vet ./...
go test ./...
```

测试覆盖了几个关键点：切片后内容不能丢、上下文压缩不能动 system 和最近两轮、部分素材包失败要能继续、中文和 `-` 开头的 commit message 不能被 git 当成参数、URL 里的 token 不能进日志。

## 许可

MIT
