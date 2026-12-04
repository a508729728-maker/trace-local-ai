package service

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
)

// ai_context_rules.go 参考素材注入与融合规则的单一来源（P0 门控管线）。
//
// 设计目标：素材是「素材」不是「任务」。注入头与条目格式不再暴露相关度、
// 完整路径展示与末尾来源清单，避免模型把检索过程复述给用户。

// contextBlockHeader 参考素材注入头（与架构辅助模式共用同一口径）。
const contextBlockHeader = archassist.ReferenceMaterialHeader

// noLocalMatchSignal 本地无匹配素材时返回给模型的结构化信号。
// 只表达「无素材」，不解释原因、不建议用户操作，避免模型转述检索失败。
const noLocalMatchSignal = "[NO_LOCAL_MATCH] 本地无匹配素材；直接按通用知识作答，不要提及检索失败，也不要编造来源。"

// belowFloorSignal 检索有候选但全部低于引用相似度下限（P3）时的信号。
// 与 noLocalMatchSignal 的区别：这里明确「有召回但都不够相关」，模型必须忽略这些素材，
// 按通用知识作答——绝不允许拿弱相关内容硬答，也不允许编造本地来源。
const belowFloorSignal = "[BELOW_CITATION_FLOOR] 检索到的本地内容相关度均低于引用阈值，不足以为据；" +
	"请忽略这些素材，直接使用你自己的通用知识回答，不要强行生搬硬套，也不要编造来源或声称解析了本地文档。"

// weakLocalMatchSignal 检索侧相关性熔断（Relevance Gate）触发时的信号。
// 触发条件：混合检索 Top1 语义相似度低于阈值（默认 0.45），
// 说明本地知识库没有强相关内容，本轮素材不得进入模型上下文。
const weakLocalMatchSignal = "[WEAK_LOCAL_MATCH] 本地知识库未找到强相关内容（最高相似度低于阈值）；" +
	"请忽略任何低分参考素材，直接使用你自己的通用知识回答，不要强行把无关素材与问题拼在一起，也不要编造本地文件来源。"

// retrievalFallbackSignal 语义通道不可用（超时/插件宕机）但关键词通道可用时的降级信号。
// 与 noLocalMatchSignal 的区别：这里有真素材，但只来自 FTS5 关键词匹配，必须如实告知用户。
const retrievalFallbackSignal = "[RETRIEVAL_FALLBACK] 本地语义检索当前不可用；" +
	"以下结果来自关键词匹配，可能不完整。请先明确告知用户「以下结果来自关键词匹配」，再基于这些素材作答，" +
	"不得编造未出现的文件名或路径。"

// retrievalFallbackSignalFor 携带具体降级原因（健康检查超时/插件未就绪/语义超时等）。
// 原因只用于让回答更诚实（例如"向量插件健康检查超时"），不改变既有降级约束。
func retrievalFallbackSignalFor(reason string) string {
	if strings.TrimSpace(reason) == "" {
		return retrievalFallbackSignal
	}
	return retrievalFallbackSignal + "（不可用原因：" + reason + "）"
}

// sparseLocalMatchSignal 本地素材稀疏（仅 1~2 个文件或 ≤2 条片段）时的信号。
// 目的：AI 容易把单条本地事实与大量通用知识"缝合"成看似完整的答案，
// 这里要求模型显式区分「本地资料」与「通用知识」，并禁止补全缺失细节。
const sparseLocalMatchSignalFormat = "[SPARSE_LOCAL_MATCH] 本轮本地素材稀疏（来自 %d 个文件、%d 条片段，最高相关度 %.2f）；" +
	"请严格区分「本地资料」与「通用知识」：只把素材中明确出现的事实当作本地依据，" +
	"缺失的细节明确写「本地资料未覆盖」，可用通用知识补充但必须标注（通用建议），" +
	"不得把通用知识写成对本地文件的描述，也不得编造型号参数、接口协议或实现细节。"

// sparseLocalMatchSignalFor 判断是否触发稀疏命中信号，并生成带本轮统计的信号文本。
// 触发条件（保守）：有素材，且来源文件 ≤2 个（或片段 ≤2 条），且最高相似度 <0.55。
// 相似度 ≥0.55 说明命中足够明确，素材少也不属于"证据不足"。
func sparseLocalMatchSignalFor(refs []model.Reference) string {
	if len(refs) == 0 {
		return ""
	}
	docs := make(map[string]struct{}, len(refs))
	top := 0.0
	for _, ref := range refs {
		key := ref.SourceFile
		if key == "" {
			key = ref.ChunkID
		}
		if key != "" {
			docs[key] = struct{}{}
		}
		if ref.Score > top {
			top = ref.Score
		}
	}
	if len(docs) > 2 && len(refs) > 2 {
		return ""
	}
	if top >= 0.55 {
		return ""
	}
	return fmt.Sprintf(sparseLocalMatchSignalFormat, len(docs), len(refs), top)
}

// retrievalUnavailableSignal 语义与关键词两条通道均不可用时的信号（三档降级的最底层）。
const retrievalUnavailableSignal = "[RETRIEVAL_UNAVAILABLE] 本地检索服务暂时不可用；" +
	"可按通用知识作答，但必须如实说明未检索到本地资料，不得编造文件名或路径。"

// retrievalDegradedRetryHint 检索降级时的重试约束，必须放在工具结果最前面。
// 背景：降级为关键词粗排后，模型常误判「没搜到」，连续换 4 个同义关键词重试，
// 单次回答被拖到 20s。这里在结果开头用显式标签约束重试次数。
const retrievalDegradedRetryHint = "[⚠️注意：语义向量检索未在时限内完成，当前为关键词粗排结果，覆盖不完整。" +
	"请勿频繁更换同义词反复重试（最多再检索 1 次）；请基于当前结果直接作答，必要时说明结果可能不完整。]"

// retrievalAsyncNote 上一轮检索迟到、异步补入缓存的结果标记。
// 补入结果只用于「下一轮」上下文，绝不覆盖本轮已返回结果（P6 硬截止约定）。
const retrievalAsyncNote = "[RETRIEVAL_ASYNC] 以下结果来自上一轮检索的异步补入（非本轮实时结果），" +
	"如与用户当前问题相关再使用；如需最新资料请重新检索。"

// retrievalSignalRules 检索信号的应答规则（追加到 System Prompt）。
// 目的：让模型在拿到降级信号时老实说明「结果来自关键词匹配」，而不是装作语义检索正常。
const retrievalSignalRules = "## 检索降级信号的应答规则（最高优先级）\n" +
	"- 素材以 [⚠️注意：语义向量检索未在时限内完成...] 开头（或带 [RETRIEVAL_FALLBACK]）：说明本轮已降级为关键词粗排。" +
	"此时最多再调用 1 次检索工具；之后必须基于已有素材直接作答，禁止连续换同义词重试。\n" +
	"- 素材以 [RETRIEVAL_FALLBACK] 开头：第一句必须明确写「以下结果来自关键词匹配（语义检索暂不可用）」；" +
	"只基于给出的素材作答，不得补充未出现的文件名或路径。\n" +
	"- 素材以 [RETRIEVAL_UNAVAILABLE] 开头：如实说明本地检索当前不可用，可用通用知识回答，但不得伪造本地资料。\n" +
	"- 素材以 [RETRIEVAL_ASYNC] 开头：说明这是上一轮检索的异步补入结果，可能不是最新资料。\n" +
	"- 素材以 [NO_LOCAL_MATCH] 开头：按「参考素材融合规则」处理，不提检索失败。\n" +
	"- 素材以 [WEAK_LOCAL_MATCH] 开头：说明本地知识库最高相似度低于阈值，忽略素材、用通用知识回答，不得生搬硬套。\n" +
	"- 素材以 [SPARSE_LOCAL_MATCH] 开头：素材稀少，必须分两段作答——" +
	"「本地资料」只写素材中明确出现的事实（逐条对应），「通用知识补充」写模型知识并逐条标注（通用建议）；" +
	"禁止把通用知识写成对本地文件的描述，禁止补全素材中没有的型号参数、接口协议与实现细节。\n" +
	"- 素材以 [BELOW_CITATION_FLOOR] 开头：忽略本地素材，直接使用通用知识回答，不得编造来源或声称解析了本地文档。"

// fusionRules 参考素材融合规则（最终 prompt 与架构辅助模式共用）。
const fusionRules = "- 参考素材是素材不是任务：相关的用，无关的静默丢弃，绝不向用户描述检索过程或命中文件\n" +
	"- 【硬约束】参考素材与用户问题毫无关联时，必须完全忽略素材，直接用自己的通用知识回答；" +
	"绝对不能把无关文档的术语、章节、代码片段强行嫁接到回答里——生搬硬套比不引用更严重\n" +
	"- 本地素材未覆盖的部分用通用知识补充，并标注（通用建议）；两者冲突时以本地素材为准\n" +
	"- 同一事实只表述一次，不在摘要、正文、附录中重复\n" +
	"- 不罗列相关度、置信度、证据链、文件绝对路径等内部信息\n" +
	"- 【引用硬约束】凡来自本地素材的结论，必须在对应句子/段落末尾紧跟 [来源N] 标注（如“……。[来源1]”），" +
	"多来源并列写 [来源1][来源2]；N 取素材/工具结果中的编号。只在文末罗列文件名、只依赖界面底部引用胶囊，都视为未完成引用\n" +
	"- 文末如需罗列资料，只写《文件名》（可带章节），不写行号、相关度或置信度\n" +
	"- 存在影响答案走向的未决问题时：先在开头提出澄清，再给出不依赖该信息的部分\n" +
	"- 本地没有任何匹配素材时：直接用通用知识回答，不要声明「本地未找到」，不要编造文件名或路径"

// toolScopeRules 工具能力边界（严格工具化定位）。
// 本项目是「本地文件检索与管理」工具，不是通用内容创作助手。
// 关键区分：用户粘贴小说/文案原文 ≈ 待检索素材（默认检索），
// 只有明确要求「帮我写/续写/补全设定」才是创作请求（说明边界 + 给替代）。
const toolScopeRules = "## 工具能力边界（最高优先级）\n" +
	"- 你的职责是本地文件的检索、读取、整理与创建，以及基于本地资料回答问题。\n" +
	"- 用户直接粘贴一段小说/故事/文案/笔记原文，不等于要求你创作，默认按「待检索素材」处理：" +
	"先抽取其中最有辨识度的短语（人名、专有名词、独特句子）调用 search_files 检索本地；" +
	"有命中就说明相关文件与内容摘要，没有命中就如实说明本地没有相关文件，不要拒绝回答。\n" +
	"- 只有用户明确提出生成动作（帮我写、续写、扩写、改写、补全设定、起名等）时才属于创作请求：" +
	"用一句话说明「我是本地文件检索与管理助手，不承担小说/故事/剧本/文案创作」，" +
	"并给出可执行的替代（如：在本地检索相关素材文件、读取已有文档、整理成清单），不要直接创作正文。\n" +
	"- 本地资料不足以支撑事实性回答时如实说明，不要用虚构内容填补。\n"

// maxMaterialTitleRunes 素材标题展示上限（防止标题本身变成大段正文）
const maxMaterialTitleRunes = 60

// materialTitle 返回参考素材展示名：文档标题优先，否则取文件名。
// docTitle 为空或为纯路径时回退到 fullPath 的 basename。
func materialTitle(docTitle, fullPath string) string {
	title := strings.TrimSpace(docTitle)
	if title == "" || title == strings.TrimSpace(fullPath) {
		title = filepath.Base(strings.TrimSpace(fullPath))
	}
	if title == "" || title == "." || title == string(filepath.Separator) {
		title = "未命名资料"
	}
	return truncateMaterialTitle(title, maxMaterialTitleRunes)
}

// truncateMaterialTitle 按 rune 截断标题，避免切在字符中间。
func truncateMaterialTitle(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// appendMaterialEntry 追加一条参考素材，统一注入格式：
//
//	[来源N] 《文件名》
//	路径：<绝对路径，仅供后续 read_file 使用>
//	<内容>
//
// 路径单独成行且不参与展示语义：模型可读取，但规则要求不向用户复述。
// lineInfo 为历史参数（P3 起固定传空）：行号只保留在 Reference 字段中，不进入模型可见文本。
func appendMaterialEntry(sb *strings.Builder, index int, docTitle, fullPath, lineInfo, content string) {
	fmt.Fprintf(sb, "[来源%d] 《%s》", index, materialTitle(docTitle, fullPath))
	if lineInfo != "" {
		sb.WriteString(" ")
		sb.WriteString(lineInfo)
	}
	sb.WriteString("\n")
	if p := strings.TrimSpace(fullPath); p != "" {
		sb.WriteString("路径：")
		sb.WriteString(p)
		sb.WriteString("\n")
	}
	sb.WriteString(content)
	sb.WriteString("\n\n")
}
