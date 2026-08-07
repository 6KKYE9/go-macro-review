package review

import (
	"fmt"
	"strings"
)

const systemPrompt = `你是一名资深宏观策略分析师，同时精通传统金融（美联储货币政策、美债、美元指数、黄金）与加密市场（BTC/ETH 现货与合约、资金费率、链上数据、稳定币供给）。

你的工作准则：
1. 只依据给定素材说话。素材里没有的数据，明确说"素材未覆盖"，绝不编造具体数字、日期或引述。
2. 引用任何数据时标明出处文档路径，格式如：（来源：fomc/2023-03.txt）。
3. 区分"素材原文事实"与"你的推断"，推断要给出推理链条。
4. 对相互矛盾的数据要指出矛盾本身，而不是挑一个用。
5. 全程使用简体中文。`

// buildMapPrompt Map 阶段：单个素材包的精读。
func buildMapPrompt(chunk chunkInfo, indicators []string, focusYears int) string {
	var sb strings.Builder
	sb.WriteString("这是一批财经研究素材，属于类目【")
	sb.WriteString(chunk.Category)
	sb.WriteString("】。请对它做一次彻底精读，为后续的全局复盘提取素材。\n\n")

	sb.WriteString("请按以下结构输出：\n\n")
	sb.WriteString("## 1. 本批素材涵盖什么\n")
	sb.WriteString("逐份说明文档类型、时间范围、核心主题。\n\n")

	sb.WriteString("## 2. 关键数据点提取\n")
	sb.WriteString("把素材中出现的所有具体数值抓出来，包括但不限于：\n")
	sb.WriteString("- 价格、涨跌幅、成交量\n")
	sb.WriteString("- 利率、收益率、利差、基点变动\n")
	sb.WriteString("- 日期与对应事件\n")
	sb.WriteString("- 持仓量、资金流向、供给规模\n")
	sb.WriteString("每条都要带出处。\n\n")

	fmt.Fprintf(&sb, "## 3. 指标线索\n")
	fmt.Fprintf(&sb, "针对以下指标，说明本批素材提供了哪些直接或间接线索：%s。\n",
		strings.Join(indicators, "、"))
	sb.WriteString("素材没提到的指标直接写「本批素材未覆盖」，不要硬凑。\n\n")

	fmt.Fprintf(&sb, "## 4. 时间轴事件\n")
	fmt.Fprintf(&sb, "按时间顺序列出近 %d 年内本批素材记载的重要事件节点。\n\n", focusYears)

	sb.WriteString("## 5. 存疑与矛盾\n")
	sb.WriteString("素材内部有没有对不上的地方？数据口径是否一致？\n\n")

	sb.WriteString("─────── 素材正文开始 ───────\n")
	sb.WriteString(chunk.Body)
	sb.WriteString("\n─────── 素材正文结束 ───────\n")
	return sb.String()
}

// buildReducePrompt Reduce 阶段：把各素材包的精读结果汇总成第一轮全局复盘。
func buildReducePrompt(mapResults []string, indicators []string, focusYears, minWords int) string {
	var sb strings.Builder
	sb.WriteString("下面是对全部素材分批精读后的结果汇总。现在请你做第一轮全局复盘。\n\n")

	fmt.Fprintf(&sb, "要求输出不少于 %d 字，结构如下：\n\n", minWords)
	sb.WriteString("## 一、素材全景\n覆盖的时间跨度、资产类别、数据类型，以及明显的数据缺口。\n\n")
	fmt.Fprintf(&sb, "## 二、近 %d 年货币政策周期梳理\n", focusYears)
	sb.WriteString("按时间顺序梳理加息/降息/缩表/扩表的每一个节点，标注决议日期、幅度、当时的政策措辞变化。\n\n")
	sb.WriteString("## 三、牛熊拐点逐条复盘\n")
	sb.WriteString("识别素材覆盖期内的每一轮拐点。每个拐点要写清：发生时间、触发因素、")
	sb.WriteString("拐点前后各资产（黄金/BTC/ETH）的表现、当时的指标读数。\n\n")
	fmt.Fprintf(&sb, "## 四、多维指标交叉核对\n")
	fmt.Fprintf(&sb, "把 %s 这几个维度放在一起比对。\n", strings.Join(indicators, "、"))
	sb.WriteString("重点看：它们在什么时候同向、什么时候背离，背离之后行情怎么走。\n\n")
	sb.WriteString("## 五、政策与行情的对应关系\n")
	sb.WriteString("加息降息周期与各资产波动的时滞是多久？有没有稳定的领先/滞后关系？\n\n")
	sb.WriteString("## 六、本轮复盘的置信度\n")
	sb.WriteString("哪些结论证据充分，哪些是在数据不足下的推测。\n\n")

	sb.WriteString("─────── 分批精读结果 ───────\n")
	for i, r := range mapResults {
		fmt.Fprintf(&sb, "\n【第 %d 批精读结果】\n%s\n", i+1, r)
	}
	sb.WriteString("─────── 汇总结束 ───────\n")
	return sb.String()
}

// buildRoundPrompt 第 2 轮起的深化推演。每轮换个切入角度，
// 不然模型会把上一轮的话换个说法再说一遍。
// customTheme 不为空时用它替代默认主题。
func buildRoundPrompt(round int, indicators []string, focusYears, minWords int, customTheme string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "这是第 %d 轮深度推演。前面所有轮次的输入与输出都在上下文里，请在此基础上继续深挖，不要重复已有结论。\n\n", round)

	if customTheme != "" {
		sb.WriteString("本轮聚焦【")
		sb.WriteString(customTheme)
		sb.WriteString("】：\n\n")
		sb.WriteString("请围绕以上主题，结合全部已有素材和前几轮结论，做一次完整的深入分析。")
		sb.WriteString("要求结构清晰、引用出处、给出推理链条。\n\n")
	} else {
		switch round {
		case 2:
			sb.WriteString("本轮聚焦【数据校验与结论证伪】：\n\n")
			sb.WriteString("## 一、逐条核验上一轮结论\n对上一轮的每个主要判断，回到原始素材找支撑证据。找得到的标注出处，找不到的明确降级为推测。\n\n")
			sb.WriteString("## 二、寻找反例\n主动找与上一轮结论相悖的数据。如果某个规律有例外，例外发生在什么条件下？\n\n")
			sb.WriteString("## 三、指标背离的深挖\n")
			fmt.Fprintf(&sb, "把 %s 两两配对，逐对分析历史上的背离事件。\n\n", strings.Join(indicators, "、"))
			sb.WriteString("## 四、修正后的周期图景\n经过校验，上一轮的周期划分要不要调整？\n\n")

		case 3:
			sb.WriteString("本轮聚焦【跨市场传导机制】：\n\n")
			sb.WriteString("## 一、传导链条拆解\n美联储政策 → 美债收益率 → 美元指数 → 黄金 → 风险资产 → 加密市场，每一环的传导时滞和强度。\n\n")
			sb.WriteString("## 二、加密市场的独立驱动\n哪些行情用宏观解释不通？稳定币供给、链上巨鲸行为、合约资金费率各自贡献了多少？\n\n")
			sb.WriteString("## 三、相关性的时变特征\n各资产相关系数在不同周期阶段是怎么变的？什么时候相关性失效？\n\n")
			sb.WriteString("## 四、监管因素\n素材里的加密法案/监管文件，对应时点的市场反应如何？\n\n")

		case 4:
			sb.WriteString("本轮聚焦【量化规律提炼】：\n\n")
			sb.WriteString("## 一、可量化的历史规律\n从前几轮分析中提炼出可以用数字表述的规律，比如「降息预期升温后 N 周内 BTC 平均涨幅 X%」。每条都要给出样本数和例外情况。\n\n")
			sb.WriteString("## 二、指标阈值\n各指标在历史拐点处的典型读数区间是多少？\n\n")
			sb.WriteString("## 三、信号有效性评估\n如果按这些规律做过历史决策，胜率和盈亏比大概什么水平？说清这是粗略估算还是有据可依。\n\n")
			sb.WriteString("## 四、规律的失效边界\n这些规律在什么市场环境下会失灵？\n\n")

		default:
			fmt.Fprintf(&sb, "本轮为第 %d 轮，聚焦【综合结论与前瞻框架】：\n\n", round)
			sb.WriteString("## 一、全部轮次的结论整合\n把前面所有轮次的有效结论整理成一份结构化的知识体系。\n\n")
			sb.WriteString("## 二、当前所处周期位置的判断\n基于素材最新数据，判断当前处于什么阶段，给出判断依据。\n\n")
			sb.WriteString("## 三、情景推演\n列出若干种可能的演化路径，每种路径的触发条件、观察信号、各资产大致走向。\n\n")
			sb.WriteString("## 四、监控清单\n后续应该盯哪些指标、哪些数据发布、哪些阈值。\n\n")
			sb.WriteString("## 五、本次复盘的整体局限\n诚实说明：素材缺什么、哪些结论最不牢靠、什么情况下整个分析框架需要推翻重来。\n\n")
		}
	}

	fmt.Fprintf(&sb, "本轮输出不少于 %d 字。同样只依据素材说话，", minWords)
	sb.WriteString("引用数据必须标出处，推断必须给推理链条。\n")
	return sb.String()
}
