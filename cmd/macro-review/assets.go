package main

const configTemplate = `# go-macro-review 配置
# 日常只需要改 model.api_key 和 git.remote_url，其余保持默认即可跑。

project:
  name: 宏观复盘

paths:
  materials: materials    # 研报往这儿丢
  reports: reports        # 报告输出
  logs: logs              # 日志
  cache: .cache

model:
  # 任何 OpenAI 兼容接口都能用，下面列几个常见的：
  #   DeepSeek  https://api.deepseek.com/v1        deepseek-chat
  #   月之暗面   https://api.moonshot.cn/v1         moonshot-v1-128k
  #   通义千问   https://dashscope.aliyuncs.com/compatible-mode/v1   qwen-max
  #   OpenAI    https://api.openai.com/v1          gpt-4o
  base_url: https://api.deepseek.com/v1
  api_key: ""             # 留空则走本地模拟引擎，流程照跑但没有真实分析
  name: deepseek-chat
  temperature: 0.3
  max_tokens: 8192        # 单次输出上限
  timeout_sec: 600
  retry: 3
  concurrency: 3          # 分批精读的并发数，太高容易被限流

context:
  max_tokens: 128000      # 模型上下文窗口，按你用的模型改
  reserve_output: 8192    # 给输出留的空间
  chars_per_token: 1.6    # 中英混排的经验值
  chunk_overlap: 200      # 切分超长文档时的重叠字符数
  merge_small_files: true

review:
  rounds: 5               # 迭代轮次
  min_words_cn: 10000     # 每轮要求的最少字数
  focus_years: 3
  skip_map_phase: false   # 素材少时可设 true，省一次调用
  temperature_decay: 0.0  # 每轮温度衰减幅度，例如 0.05 即每轮降温 5%。0 不衰减
  # round_themes:         # 可选，自定义每轮主题。不配就用默认（数据校验→跨市场传导→量化→综合）
  #   - 全局复盘
  #   - 数据校验与结论证伪
  #   - 跨市场传导机制
  #   - 量化规律提炼
  #   - 综合结论与前瞻框架
  indicators:
    - RSI
    - MACD
    - EMA
    - 资金费率
    - 美债收益率
    - 美元指数

fetch:
  enabled: false          # 设 true 则每次运行前自动抓一遍公开数据
  fomc_from: 2021
  proxy_url: ""           # 例如 http://127.0.0.1:7890，访问币安可能需要
  sources:
    - fomc
    - treasury
    - klines
    # - feargreed         # 加密恐惧贪婪指数（免费无需key）
    # - coingecko         # CoinGecko 市值数据（免费无需key，有速率限制）
    # - vix               # VIX 恐慌指数（免费无需key）
  klines:
    symbols:
      - BTCUSDT
      - ETHUSDT
    interval: 1h
    limit: 2000
  feargreed:
    limit: 365            # 取最近多少天
  coingecko:
    coins:                # 币种ID，Coingecko 的 coin id
      - bitcoin
      - ethereum
    days: 365
  vix:
    days: 500             # 数据点数

git:
  enabled: true
  remote_url: ""          # 例如 git@gitee.com:你的用户名/go-macro-review.git
  branch: main
  commit_message: 自动提交：宏观复盘流程运行完成
  user_name: ""
  user_email: ""
  auto_push: true

log:
  level: info             # debug / info / warn / error
  dump_request: true      # 完整请求报文单独存到 logs/dumps/
  dump_response: true
  max_dump_chars: 0       # 0 表示不截断
  console_color: true
  keep_days: 30

report:
  format: markdown        # markdown / json / html / all（all 输出三种格式）
`

var materialGuides = map[string]string{
	"fomc/说明.md": `# 美联储会议纪要

跑 ` + "`macro-review -fetch`" + ` 会自动从 federalreserve.gov 抓，抓下来直接落在这个目录。

手动补充的话，官网地址：
https://www.federalreserve.gov/monetarypolicy/fomccalendars.htm

txt / md / html / pdf 都能读。
`,

	"treasury/说明.md": `# 美债收益率

` + "`-fetch`" + ` 会从美国财政部官网抓每日收益率曲线 CSV。

手动下载：
https://home.treasury.gov/resource-center/data-chart-center/interest-rates/TextView

CSV 放进来就行，程序会自动算出各期限的最高最低和区间变动。
`,

	"klines/说明.md": `# K线数据

` + "`-fetch`" + ` 从币安公开接口抓，默认 BTCUSDT / ETHUSDT 的 1h 线。
国内网络访问币安通常要配 ` + "`fetch.proxy_url`" + `。

黄金的 K 线币安没有，需要自己从别处导出 CSV 放进来。
CSV 只要有表头和数值列就能识别，列名不限。
`,

	"columns/说明.md": `# 宏观专栏文章

金十、金投网这类站点有反爬和版权限制，程序不去抓，需要你自己整理。

可行的办法：
- 站点自己的导出功能
- 浏览器插件批量存成 txt/md
- 有 API 的话自己写个小脚本导出

一篇一个文件，文件名带上日期方便模型理解时间线，比如 2024-03-15-美联储议息前瞻.txt
`,

	"funding/说明.md": `# 交易所费率与合约数据

各家交易所的资金费率历史通常在自己的 API 里，多数需要注册密钥。

- 币安：/fapi/v1/fundingRate
- OKX：/api/v5/public/funding-rate-history

导出成 CSV 放这儿即可。
`,

	"onchain/说明.md": `# 链上数据

巨鲸持仓、大额转账这类数据来源：
- Glassnode / CryptoQuant（付费）
- Arkham / Nansen（部分免费）
- 区块浏览器自己导

程序不抓这些，导出 CSV 或 JSON 放进来即可。
`,

	"stablecoin/说明.md": `# 稳定币供给报告

- Tether 透明度页面
- Circle 月度储备报告（PDF）
- DefiLlama 稳定币板块可导出 CSV

PDF 能直接读，但扫描件读不出来，那种先做 OCR 转成 txt。
`,

	"regulation/说明.md": `# 加密相关法案与监管文件

- 美国国会 congress.gov
- SEC / CFTC 官网
- 欧盟 MiCA 原文

原文 PDF 或 txt 都行。法案通常很长，程序会自动切片处理，不会丢内容。
`,

	"feargreed/说明.md": `# 加密恐惧贪婪指数

数据来源 alternative.me，完全免费无需密钥，每天凌晨更新一次（UTC）。
数值 0 表示极度恐惧，100 表示极度贪婪。

跑 ` + "`macro-review -fetch`" + ` 自动拉取，在 fetch.sources 里加 feargreed 即可。
`,

	"coingecko/说明.md": `# CoinGecko 市值与成交量

CoinGecko 免费 API，无需密钥。默认拉 BTC / ETH 的市值和成交量历史。
免费层有速率限制（每分钟 10-30 次），-fetch 会自动控速。

在 config.yaml 里可以加更多币种：
  fetch:
    coingecko:
      coins: [bitcoin, ethereum, tether, usd-coin]
`,

	"vix/说明.md": `# VIX 恐慌指数

数据来源 Yahoo Finance 历史数据接口，免费公开无需密钥。
衡量标普 500 期权隐含波动率，>30 通常表示市场恐慌。

跑 ` + "`macro-review -fetch`" + ` 自动拉取近两年日线数据。
`,
}
