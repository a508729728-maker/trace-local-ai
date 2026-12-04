package pickup

import (
	"fmt"
	"strings"
	"time"
)

// ==================== 剪贴板 → 笔记内排版 ====================
// 流程：编辑器里点「导入剪贴板」→ 前端取到文本后调本方法整理 →
// 整理结果直接插入当前笔记光标处，随笔记正常自动保存。
// 不生成标题/标签、不建新笔记：剪贴板内容只是"进到笔记里的一段"，
// 排版完仍是笔记的一部分，笔记还是那篇笔记。

// clipMaxChars 单次送模型的原文上限；超出不截断（截断会丢内容），
// 由前端回落为原样插入。
const clipMaxChars = 12000

// clipShortRunes 低于该长度的文本视为"排版无收益"，不做 AI 整理
const clipShortRunes = 16

// clipNeedsFormat 判断这段文本是否值得交给模型排版。
// 太短的片段（一句话、一个链接）排版没有收益，原样插入更快也更可控。
func clipNeedsFormat(text string) bool {
	rs := []rune(strings.TrimSpace(text))
	if len(rs) < clipShortRunes {
		return false
	}
	return true
}

// NotesClipFormat 把剪贴板文本整理成可直接插入笔记的 Markdown 段落。
// 只做排版（分段 / 列表 / 小标题 / 行动项 / 去噪声），不改写事实、不总结。
// 未配置模型或原文过长时返回 error，由前端回落为原样插入。
func (s *HostService) NotesClipFormat(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("剪贴板里没有可整理的文本")
	}
	if !clipNeedsFormat(text) {
		return text, nil
	}
	if rs := []rune(text); len(rs) > clipMaxChars {
		return "", fmt.Errorf("原文超过 %d 字，已按原样插入", clipMaxChars)
	}
	cfg := s.rt.ResolveNotesLLM()
	if cfg == nil {
		return "", fmt.Errorf("未检测到可用大模型")
	}

	start := time.Now()
	raw, err := newNavAIClient(cfg).chatOnce(buildClipFormatPrompt(), text)
	if err != nil {
		s.rt.logWarnf("[NotesClip] format failed: model=%s err=%v", cfg.Model, err)
		return "", fmt.Errorf("AI 请求失败：%w", err)
	}
	out := stripClipFence(raw)
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("AI 没有返回可用内容")
	}
	s.rt.logInfof("[NotesClip] format ok: model=%s took=%s chars=%d",
		cfg.Model, time.Since(start).Round(time.Millisecond), len([]rune(text)))
	return out, nil
}

// buildClipFormatPrompt 排版提示词：只重排格式，不生成标题标签、不改写内容
func buildClipFormatPrompt() string {
	var sb strings.Builder
	sb.WriteString("你是桌面笔记插件的「剪贴板排版」助手：用户把一段复制来的文本直接插进正在写的笔记，你只负责把它排成好读的 Markdown。\n")
	now := time.Now()
	fmt.Fprintf(&sb, "当前时间：%s（%s）\n\n", now.Format("2006-01-02 15:04"), weekdayCN(now))
	sb.WriteString(`输出要求：
1. 只输出排版后的 Markdown 正文，不要任何解释、不要用代码围栏包裹整篇；
2. 完整保留原文信息：事实、数字、日期、链接、代码与表格不得删改；不要总结、不要扩写、不要虚构；
3. 去噪：删掉复制带进来的导航、广告、页脚、"展开全文"、"返回顶部"、重复段落与多余空行；
4. 排版：长文按主题分段，必要时补 ## / ### 小标题（从二级起，不要用 #）；
   并列信息改无序列表，有先后顺序改有序列表；
   明确的行动项写成 - [ ] 事项，原文有明确日期时间时写成行内 @YYYY-MM-DD HH:MM；
5. 原文已经排版良好时只做最小修正，不要重写；
6. 原文极短或只是一句话时，原样返回即可。
`)
	return sb.String()
}

// stripClipFence 只剥掉包裹整篇正文的一层代码围栏，保留正文内部的代码块
func stripClipFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) < 3 {
		return s
	}
	if !strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
		return s
	}
	return strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
}
