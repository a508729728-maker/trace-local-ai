package service

import (
	"encoding/json"
	"strings"
)

// 本文件负责拦截「模型把工具调用写成正文文本」的泄漏内容。
//
// 背景：旧版提示词让模型用 {"action":"execute",...} 这类正文 JSON 表达工具调用，
// 流式输出时这些 JSON 会原样进入聊天气泡；同时该协议不具备受控执行能力
// （V1 起已明确禁止扫描回复文本自动执行，见 ai_service.go chatViaPlugin 注释）。
// 正确处理是：正文里的工具调用 JSON 一律拦截——不下发前端、不自动执行，
// 由调用方改为走受控的 function calling / 本地索引检索通道。

// leakedToolActions 旧「正文 JSON 工具协议」的动作名集合
var leakedToolActions = map[string]struct{}{
	"execute": {},
	"search":  {},
	"read":    {},
	"create":  {},
	"rename":  {},
	"copy":    {},
	"move":    {},
	"delete":  {},
	"mkdir":   {},
	"open":    {},
}

// isLeakedToolCallJSON 判断一段文本是否为工具调用 JSON（而非正常回答里的 JSON 片段）
func isLeakedToolCallJSON(text string) bool {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return false
	}
	if _, ok := obj["tool_calls"]; ok {
		return true
	}
	if raw, ok := obj["action"]; ok {
		var action string
		if json.Unmarshal(raw, &action) == nil {
			if _, hit := leakedToolActions[strings.ToLower(strings.TrimSpace(action))]; hit {
				return true
			}
		}
	}
	// OpenAI function call 形状：{"name":"search_files","arguments":"{...}"}
	if _, hasName := obj["name"]; hasName {
		if _, hasArgs := obj["arguments"]; hasArgs {
			return true
		}
	}
	return false
}

// looksLikeToolCallPrefix 判断一段不完整 JSON 是否已明显是工具调用（流被截断时兜底）
func looksLikeToolCallPrefix(raw string) bool {
	if strings.Contains(raw, `"tool_calls"`) {
		return true
	}
	if !strings.Contains(raw, `"action"`) {
		return false
	}
	for action := range leakedToolActions {
		if strings.Contains(raw, `"`+action+`"`) {
			return true
		}
	}
	return false
}

// stripLeakedToolCalls 移除文本中的工具调用 JSON（含 ```json 围栏），返回清理后的文本
func stripLeakedToolCalls(text string) (string, bool) {
	f := newToolCallFilter()
	out := f.Write(text) + f.Flush()
	return out, f.Leaked()
}

// 过滤器的三种状态
const (
	filterModeText = iota
	filterModeJSON
	filterModeFence
)

// toolCallFilter 增量文本过滤器：边收流边剥离工具调用 JSON。
// 普通文本原样放行；从 '{' 或 ``` 围栏起始开始暂存，判定为非工具调用后原样放行，
// 判定为工具调用则丢弃并置 Leaked()。
type toolCallFilter struct {
	buf       strings.Builder
	mode      int
	depth     int
	inString  bool
	escaped   bool
	fenceTail int
	leaked    bool
}

func newToolCallFilter() *toolCallFilter {
	return &toolCallFilter{mode: filterModeText}
}

// Leaked 是否拦截过工具调用 JSON
func (f *toolCallFilter) Leaked() bool { return f.leaked }

// Write 接收一段增量文本，返回可以安全下发的文本
func (f *toolCallFilter) Write(delta string) string {
	var out strings.Builder
	i := 0
	for i < len(delta) {
		if f.mode == filterModeText {
			if strings.HasPrefix(delta[i:], "```") {
				f.mode = filterModeFence
				f.fenceTail = 0
				f.buf.Reset()
				f.buf.WriteString("```")
				i += 3
				continue
			}
			if delta[i] == '{' {
				f.mode = filterModeJSON
				f.depth = 1
				f.inString = false
				f.escaped = false
				f.buf.Reset()
				f.buf.WriteByte('{')
				i++
				continue
			}
			out.WriteByte(delta[i])
			i++
			continue
		}

		c := delta[i]
		f.buf.WriteByte(c)
		i++

		if f.mode == filterModeFence {
			if c == '`' {
				f.fenceTail++
				if f.fenceTail == 3 {
					f.finishFence(&out)
				}
			} else {
				f.fenceTail = 0
			}
			continue
		}

		// JSON 配平（字符串内的括号不计入）
		if f.inString {
			switch {
			case f.escaped:
				f.escaped = false
			case c == '\\':
				f.escaped = true
			case c == '"':
				f.inString = false
			}
			continue
		}
		switch c {
		case '"':
			f.inString = true
		case '{':
			f.depth++
		case '}':
			f.depth--
			if f.depth == 0 {
				f.finishJSON(&out)
			}
		}
	}
	return out.String()
}

// Flush 结束流：把未决内容判定后放行或丢弃
func (f *toolCallFilter) Flush() string {
	var out strings.Builder
	switch f.mode {
	case filterModeJSON:
		raw := f.buf.String()
		if isLeakedToolCallJSON(raw) || looksLikeToolCallPrefix(raw) {
			f.leaked = true
		} else {
			out.WriteString(raw)
		}
	case filterModeFence:
		f.finishFence(&out)
	}
	f.buf.Reset()
	f.mode = filterModeText
	f.depth = 0
	f.inString = false
	f.escaped = false
	f.fenceTail = 0
	return out.String()
}

func (f *toolCallFilter) finishJSON(out *strings.Builder) {
	raw := f.buf.String()
	if isLeakedToolCallJSON(raw) {
		f.leaked = true
	} else {
		out.WriteString(raw)
	}
	f.buf.Reset()
	f.mode = filterModeText
	f.depth = 0
	f.inString = false
	f.escaped = false
}

func (f *toolCallFilter) finishFence(out *strings.Builder) {
	raw := f.buf.String()
	inner := strings.TrimSuffix(raw, "```")
	inner = strings.TrimPrefix(inner, "```")
	inner = strings.TrimSpace(inner)
	// 跳过 ```json 这类语言标记行
	if !strings.HasPrefix(inner, "{") {
		if idx := strings.IndexByte(inner, '\n'); idx >= 0 {
			inner = strings.TrimSpace(inner[idx+1:])
		}
	}
	if isLeakedToolCallJSON(inner) || looksLikeToolCallPrefix(inner) {
		f.leaked = true
	} else {
		out.WriteString(raw)
	}
	f.buf.Reset()
	f.mode = filterModeText
	f.fenceTail = 0
}
