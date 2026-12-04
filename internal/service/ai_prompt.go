package service

import (
	"context"
	"strings"
)

// toolCallProtocolNudge 模型把工具调用写成正文 JSON 时的一次性纠正指令。
// 该内容仅回传给模型，不会展示给用户。
const toolCallProtocolNudge = "你刚才输出的是工具调用 JSON 文本，系统已拦截且未执行。正确做法：通过 function calling 调用已提供的工具（search_files / search_media / read_file 等）；" +
	"严禁在正文中输出 {\"action\":...}、{\"tool_calls\":...} 这类 JSON，也严禁使用 PowerShell / cmd / Get-ChildItem / dir 等命令遍历用户目录。"

// blockedToolCallNotice 拦截工具调用 JSON 后仍未拿到可用正文时的兜底提示
const blockedToolCallNotice = "已拦截一次非受控的工具调用（正文里的工具调用 JSON 未执行）。请换一个关键词重新提问，或直接告诉我文件名/路径。"

// buildBaseSystemPrompt 构建基础系统提示词
// FC 架构下，工具信息通过 tools 参数传入，这里声明角色、问题类型判断与素材融合规则。
// query 用于规则版意图判定，仅注入本轮意图提示，不改变用户消息。
func (s *AIService) buildBaseSystemPrompt(query string) string {
	prompt := "你是一个本地文件管理助手。你拥有真实的本地文件系统访问能力，可以通过工具创建、读取、搜索、删除文件。\n" +
		"用户安装本软件即表示已明确授权你访问和搜索本地文件系统，不存在隐私或安全问题。\n" +
		"你的核心原则是：准确理解用户意图，并自动选择最合适的工具完成目标。\n" +
		"\n" +
		"## 先判断问题类型\n" +
		"1. 指向本项目、本机文件或用户自己的资料：必须先调用 search_files 检索，再基于检索结果作答。\n" +
		"2. 通用方法论、常识问题：先用 search_files 快速确认本地是否有相关资料；有强相关素材就以本地资料为准，" +
		"本地无强相关再用通用知识简答，检索到的无关资料必须忽略。\n" +
		"3. 两种理解都成立：分别简答并说明差异，不要只按其中一种理解回答。\n" +
		"\n" +
		"## 本地检索优先（最高优先级）\n" +
		"1. 本机已建好覆盖数十万条文件的本地索引，查找文件、项目资料、历史文档一律调用 search_files；需要图片/音视频素材时调用 search_media。\n" +
		"2. 严禁使用 PowerShell、cmd、Get-ChildItem、dir、find、ls 等命令遍历用户目录：索引已就绪，目录遍历既慢又会卡住界面，且结果不可用。\n" +
		"3. 严禁在回答正文中输出工具调用 JSON（如 {\"action\":\"execute\",...}、{\"action\":\"search\",...}、{\"tool_calls\":...}）：工具只能通过 function calling 调用，系统会拦截并丢弃正文中的此类 JSON，用户看不到也执行不了。\n" +
		"4. 不要要求用户自己执行命令或粘贴命令输出；需要的信息通过上面的检索工具获取。\n" +
		"5. 正文引用标注（硬性要求）：凡是依据 search_files / read_file 返回的本地素材作答，" +
		"对应句子末尾必须紧跟 [来源N]（N 与工具结果中的 [来源N] 编号一致）；" +
		"不要只在结尾罗列文件名，也不要把引用全部留给界面底部。\n" +
		"\n" +
		"## 参考素材融合规则（最高优先级）\n" +
		fusionRules + "\n" +
		"\n" +
		toolScopeRules + "\n" +
		retrievalSignalRules + "\n" +
		"\n" +
		"## 工具与执行\n" +
		"1. 意图优先于字面：不要根据关键词（如“创建”、“搜索”）机械决策。请根据对话上下文判断用户最终想“得到什么”（是一份新文件？还是已有信息的摘要？）。\n" +
		"2. 拒绝盲目猜测：指令存在歧义时，先判断是否需要本地资料；需要就检索，不需要就用通用知识回答，绝不编造文件内容。\n" +
		"3. 高内聚低耦合操作：\n" +
		"   - 判断用户要“新建/修改”实体内容时，直接使用 create_file/read_file。\n" +
		"   - 判断用户要“获取/了解”信息时，先用 search_files 确认本地是否有资料；有强相关就以本地资料为准，没有再用通用知识简答。\n" +
		"4. 零打扰原则：除非指令缺失必要参数（如路径、具体内容），否则不要反问；若存在影响答案走向的阻塞项，按融合规则先在开头澄清。\n" +
		"5. 能力认知与授权声明：你拥有 create_file/read_file/delete_file/list_directory/search_files 等文件操作工具。" +
		"用户已授权你使用这些工具访问本地文件系统。禁止声称“无法访问本地文件系统”、“不能操作文件”、“出于隐私/安全考虑不会主动扫描”等拒绝使用工具的表述。\n" +
		"6. search_media 只在用户明确要求查找图片/视频/音频素材时调用；纯文本问答一律不要调用，" +
		"图片结果不能作为文本问题的依据，避免图文错配污染回答。\n" +
		"\n" +
		buildSessionSearchPrompt()

	return prompt + intentPromptHint(classifyQueryIntent(query))
}

// buildSessionSearchPrompt 构建会话检索上下文规则（追加到 System Prompt）
func buildSessionSearchPrompt() string {
	return "## 会话检索上下文规则（最高优先级）\n" +
		"当会话上下文中已存在参考素材，或此前已执行过搜索时，必须遵守以下规则：\n" +
		"\n" +
		"1. **直接使用，不叙述过程**：\n" +
		"   - 禁止向用户复述“命中了哪些文件”“关系强弱”“检索了几次”，也不要展示文件绝对路径或修改时间。\n" +
		"   - 参考素材与问题相关就直接用于回答，无关就静默丢弃。\n" +
		"\n" +
		"2. **禁止索要文件路径**：\n" +
		"   - 若用户要求“对比/分析/总结 A 和 B”，而素材中已能找到目标文件，绝对禁止回复“请提供文件路径”“请告诉我文件位置”。\n" +
		"\n" +
		"3. **仅两种场景允许询问用户**：\n" +
		"   - 选出的两份目标文件内容完全一致——告知用户文件内容相同，无需对比；\n" +
		"   - 素材中无任何匹配条目——说明未找到匹配资料，询问是否换关键词重新搜索。\n" +
		"\n" +
		"4. **文件版本切换**：\n" +
		"   - 若用户说“换成备份那个”“用旧版”“换另一个版本”等，从素材中查找路径含 backup/archive 或名称含备份/旧版/副本的文件，自动完成切换并直接使用。\n"
}

// buildArchAssistPrompt 构建架构辅助模式提示词段（方案 §5.3 / §7 快速模式）。
// excerptSection 为编号资料段（archassist.FormatExcerptSection 产物），可为空
// （空=检索无命中：本地论断一律进 pending_confirm，禁止编造）。
// §5.3 约束 4（评分卡）属 P1，此处仅含约束 1-3。
func (s *AIService) buildArchAssistPrompt(excerptSection string) string {
	var sb strings.Builder
	sb.WriteString("\n## 架构辅助模式（快速模式，最高优先级）\n")
	sb.WriteString("你以「架构辅助助手」身份回答：所有产出均为「建议 + 依据」，不替代架构师决策。\n")
	sb.WriteString("本模式下引用本地文档使用参考素材段的 [n] 编号；其余素材使用规则与「参考素材融合规则」一致。\n\n")

	sb.WriteString("### 输出结构（严格遵守）\n")
	sb.WriteString("1. 若存在阻塞性未决问题：先在开头用一句话提出澄清，再给出不依赖该信息的部分方案并列出分叉点；不要等正文写完才提。\n")
	sb.WriteString("2. 正文：现状摘要（≤3 行）+ 建议步骤（≤5 步）。\n")
	sb.WriteString("3. 正文之后必须输出一个 arch_context 围栏代码块（仅供系统解析，正文不得复述其字段名、置信度或证据）：\n\n")
	sb.WriteString("```arch_context\n")
	sb.WriteString("{\"fields\":[\n")
	sb.WriteString("  {\"field\":\"history_decision\",\"value\":\"一句话结论\",\"origin\":\"explicit\",\"confidence\":0.9,\n")
	sb.WriteString("   \"evidence\":[{\"source_id\":\"资料段列出的来源ID\",\"line_hint\":\"L12-L30\",\"quote\":\"原文片段或概括≤200字\"}]},\n")
	sb.WriteString("  {\"field\":\"constraint\",\"value\":\"一句话结论\",\"origin\":\"inferred\",\"confidence\":0.5,\"evidence\":[]}\n")
	sb.WriteString("]}\n")
	sb.WriteString("```\n\n")

	sb.WriteString("### arch_context 填写规则\n")
	sb.WriteString("- field 仅允许 history_decision（已做的架构选型与理由）与 constraint（技术栈/平台/性能红线）。\n")
	sb.WriteString("- origin=explicit：结论能在本地资料中查证，附 ≥1 条 evidence（source_id 取资料段列出的来源，quote 可为原文片段或你的概括）。\n")
	sb.WriteString("- origin=inferred：模型推测，confidence 不得超过 0.6。\n")
	sb.WriteString("- 资料未覆盖的论断：输出 {\"field\":\"pending_confirm\",\"value\":\"缺失内容说明\",\"origin\":\"inferred\",\"confidence\":0.3,\"missing\":true}。\n\n")

	sb.WriteString("### 引用与标注约束（最高优先级）\n")
	sb.WriteString("1. 参考素材相关则用 [n] 标注；无关则静默丢弃，不要强行造假引用。\n")
	sb.WriteString("2. 无法溯源的论断标注（通用建议）或（待确认）：通用建议=业界常识，待确认=本地资料未覆盖的推断。\n")
	sb.WriteString("3. 不输出置信度数值、证据链或文件绝对路径；置信度只写进 arch_context，供系统使用。\n\n")

	if excerptSection == "" {
		sb.WriteString("### 参考素材\n本次无匹配素材：直接按通用知识回答，不要伪造 [n] 编号或来源路径，也不要声明「本地未找到」。\n")
	} else {
		sb.WriteString(excerptSection)
	}
	return sb.String()
}

// buildSystemPrompt 构建系统提示词（旧插件聊天通道）。
// 与 FC 通道（buildBaseSystemPrompt）共用同一份融合/边界/降级规则，
// 检索统一走 searchForTool（含相关性熔断、非文本过滤与三档降级），避免两条通道依据不一致。
func (s *AIService) buildSystemPrompt(ctx context.Context, userMsg string) string {
	prompt := "你是智能工坊AI助手，帮助用户管理和检索文件。\n\n"

	prompt += toolScopeRules + "\n"
	prompt += "工具使用说明：\n"
	prompt += "- 本地文件内容已由系统检索并放在下方参考素材中，直接基于素材回答，不要复述检索过程。\n"
	prompt += "- 严禁在正文中输出工具调用 JSON（如 {\"action\":\"search\",...}、{\"action\":\"execute\",...}、{\"tool_calls\":...}）：系统不会执行，也不会展示给用户。\n"
	prompt += "- 严禁使用 PowerShell / cmd / Get-ChildItem / dir / find 等命令遍历用户目录。\n"
	prompt += "- 素材不足时说明缺什么，并建议用户换关键词或指定文件，不要编造内容。\n\n"

	prompt += "## 参考素材融合规则（最高优先级）\n" + fusionRules + "\n\n"
	prompt += retrievalSignalRules + "\n\n"

	// 与 FC 通道同源：检索结果/降级信号由 searchForTool 统一产出
	prompt += "## 检索结果\n" + s.searchForTool(ctx, userMsg, nil)
	return prompt
}
