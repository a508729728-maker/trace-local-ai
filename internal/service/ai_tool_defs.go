package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// Function Calling 工具定义（OpenAI 格式）
// LLM 自主决定是否调用、调用哪个工具
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

// toolDef 工具定义（序列化为 JSON 传给 LLM）
type toolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string                 `json:"name"`
		Description string                 `json:"description"`
		Parameters  map[string]interface{} `json:"parameters"`
	} `json:"function"`
}

// getBaseToolDefs 返回基础工具（硬编码），不含动态技能
func (s *AIService) getBaseToolDefs() []toolDef {
	str := func(v string) map[string]interface{} {
		return map[string]interface{}{"type": "string", "description": v}
	}
	num := func(v string) map[string]interface{} {
		return map[string]interface{}{"type": "integer", "description": v}
	}
	return []toolDef{
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "search_files",
				Description: "搜索本地文件索引与知识库（索引已覆盖数十万条文件记录，毫秒级返回）。凡是要找文件、查资料、确认文件是否存在，一律先调本工具，不要用 PowerShell/Get-ChildItem/dir 遍历目录。如果用户明确要求创建新文件，请勿调用此工具。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query": str("搜索关键词"),
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "search_media",
				Description: "主程序媒体检索：搜索本地图片/视频/音频。支持自然语言语义描述（如「海边日落」「猫的特写」），图片走向量语义检索，视频与音频走文件名关键词匹配。当用户想找照片、截图、视频或音频文件时使用。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query":      str("自然语言描述或关键词，如「海边日落」"),
						"media_type": str("媒体类型：image（默认）/ video / audio"),
						"top_k":      num("返回数量上限，默认 8，最大 20"),
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name: "read_file",
				Description: "读取指定文件的文本内容。支持 PDF/DOCX/XLSX/PPTX 等办公文档的正文提取（无需原始字节）。" +
					"长文档可传 chapter 参数做结构定位：先传 chapter=\"list\" 获取结构地图（自动识别——" +
					"「第N章」标题 / DOCX 标题大纲 / PDF 页目录 / 无结构长文的滑动窗口地图），" +
					"再按地图提示传编号（如 chapter=\"10\"）读取对应章节/条目/页/窗口全文。" +
					"适用于「《某书》第 N 章讲了什么」「这份标书第 12 页写了啥」等章节级/段落级问题，" +
					"回答前务必用搜索命中的文件路径调用本工具核实正文，不要凭目录猜测内容。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"file_path": str("文件路径"),
						"chapter":   str("结构定位（可选）：传 \"list\" 获取结构地图（章节目录/大纲/页目录/窗口地图）；再按地图提示传编号读取对应部分全文"),
					},
					"required": []string{"file_path"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "create_file",
				Description: "用于创建新文件。当用户明确说'创建'、'新建'、'写一个'并指定了文件路径和内容时，必须使用此工具。不要先搜索再创建，除非用户额外要求检查重名。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"file_path": str("文件路径"),
						"content":   str("文件内容"),
					},
					"required": []string{"file_path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "delete_file",
				Description: "删除指定文件。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"file_path": str("文件路径"),
					},
					"required": []string{"file_path"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "list_directory",
				Description: "列出指定目录下的文件和子目录。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"dir_path": str("目录路径"),
					},
					"required": []string{"dir_path"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "open_ui",
				Description: "打开主程序内的某个界面或发起界面级操作（仅切换界面/打开弹窗，不读写文件）。当用户要求「打开知识库创建界面」「新建知识库」「跳转到知识库」等界面操作时使用。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"action": str("界面动作标识，当前支持：knowledge.create（打开知识库创建界面）"),
					},
					"required": []string{"action"},
				},
			},
		},
		{
			Type: "function",
			Function: struct {
				Name        string                 `json:"name"`
				Description string                 `json:"description"`
				Parameters  map[string]interface{} `json:"parameters"`
			}{
				Name:        "ask_user",
				Description: "向用户提问获取缺失信息。",
				Parameters: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"question": str("问题"),
					},
					"required": []string{"question"},
				},
			},
		},
	}
}

// getToolDefs 返回完整工具列表：基础工具 + 技能管理插件提供的动态技能。
func (s *AIService) getToolDefs() []toolDef {
	defs := s.getBaseToolDefs()
	if s.skillProvider == nil {
		return defs
	}
	entries, err := s.skillProvider.List(context.Background())
	if err != nil || len(entries) == 0 {
		// 插件未安装/未启动/无启用技能：不暴露 use_skill，AI 行为与现状完全一致。
		return defs
	}
	return append(defs, useSkillToolDef(entries))
}

// useSkillToolDef 生成 use_skill 工具定义（描述内联已启用技能清单，供模型自主选择）。
func useSkillToolDef(entries []skills.RemoteSkillInfo) toolDef {
	var b strings.Builder
	b.WriteString("调用本机已启用的 AI 技能（SKILL.md 指令集）。当用户任务与下列技能描述匹配时调用，返回该技能的完整执行说明。\n可用技能：\n")
	const maxEntries = 20
	const maxDescRunes = 120
	for i, e := range entries {
		if i >= maxEntries {
			b.WriteString(fmt.Sprintf("- 其余 %d 个技能未列出\n", len(entries)-maxEntries))
			break
		}
		desc := strings.TrimSpace(e.Description)
		if desc == "" {
			desc = e.Name
		}
		desc = truncateRunes(desc, maxDescRunes)
		b.WriteString(fmt.Sprintf("- %s：%s（%s）\n", e.ID, e.Name, desc))
	}
	def := toolDef{Type: "function"}
	def.Function.Name = toolNameUseSkill
	def.Function.Description = b.String()
	def.Function.Parameters = map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"name": map[string]interface{}{
				"type":        "string",
				"description": "技能 ID（必须来自可用技能清单）",
			},
			"request": map[string]interface{}{
				"type":        "string",
				"description": "用户本次的具体诉求（可选，用于让技能说明聚焦当前任务）",
			},
		},
		"required": []string{"name"},
	}
	return def
}
