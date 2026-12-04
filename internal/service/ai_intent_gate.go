package service

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
)

// ai_intent_gate.go 规则版查询意图门（P2）。
//
// 只做本地确定性判断，不新增 LLM 调用（硬路由默认关闭，待软规则效果确认后再评估）：
//   - general：通用方法论/常识，先快速确认本地是否有资料，再决定用本地资料还是通用知识；
//   - project：显式指向本项目，先检索本地资料再作答；
//   - material：用户直接粘贴了一段长文本（小说/文案/笔记原文），按待检索素材处理；
//   - ambiguous：两种理解都成立，先说明再分别简答，不注入项目资料。

// intentKind 查询意图分类
type intentKind string

const (
	// intentUnknown 空查询/无法判断（不注入任何意图提示）
	intentUnknown intentKind = ""
	// intentGeneral 通用问题
	intentGeneral intentKind = "general"
	// intentProject 针对本项目的问题
	intentProject intentKind = "project"
	// intentMaterial 用户直接粘贴的长文本素材（待检索，不是创作请求）
	intentMaterial intentKind = "material"
	// intentAmbiguous 存在两种理解
	intentAmbiguous intentKind = "ambiguous"
)

// shortQueryRuneLimit 短查询阈值（按 rune 计）：低于该长度时做去疑问词改写。
const shortQueryRuneLimit = 8

// materialTextRuneLimit 长文本阈值（按 rune 计）：达到该长度且无项目指向时，
// 视为「用户粘贴的素材原文」，默认按待检索处理，不当作创作请求。
const materialTextRuneLimit = 80

// queryIntent 查询意图与检索改写（Rewrites 只用于检索，不改写用户可见内容）
type queryIntent struct {
	Kind     intentKind
	Rewrites []string
}

// generalQuestionSignals 通用问法信号（方法论/常识）
var generalQuestionSignals = []string{
	"怎么", "如何", "为什么", "为何", "是什么", "什么是",
	"方法论", "最佳实践", "一般", "通常", "原理",
}

// queryPrefixNoise 短查询改写时剔除的口语化前缀
var queryPrefixNoise = []string{"请问", "请帮我", "帮我", "我想问", "我想", "想问"}

// queryInterrogativePrefix 短查询改写时剔除的疑问前缀
var queryInterrogativePrefix = []string{"什么是", "是什么", "怎么", "如何", "为什么", "为何"}

// queryInterrogativeSuffix 短查询改写时剔除的疑问后缀
var queryInterrogativeSuffix = []string{"是什么", "怎么办", "怎么做", "怎么处理", "？", "?", "。", "！", "!"}

// classifyQueryIntent 规则版意图分类。
//   - 命中项目信号 → project（无论是否含架构关键词）；
//   - 长文本且无项目指向 → material（用户粘贴的原文，按待检索素材处理）；
//   - 架构关键词 + 通用问法 → ambiguous（通用/项目两种理解都成立）；
//   - 仅通用问法 → general；
//   - 其余 → ambiguous（保守兜底，交给软规则处理）。
func classifyQueryIntent(query string) queryIntent {
	q := strings.TrimSpace(query)
	if q == "" {
		return queryIntent{Kind: intentUnknown}
	}

	hasProject := archassist.HasProjectSignal(q)
	hasArch := archassist.IsArchKeyword(q)
	hasGeneral := containsAnySignal(q, generalQuestionSignals)
	isLongText := utf8.RuneCountInString(q) >= materialTextRuneLimit

	kind := intentAmbiguous
	switch {
	case hasProject:
		kind = intentProject
	case isLongText:
		kind = intentMaterial
	case hasArch && hasGeneral:
		kind = intentAmbiguous
	case hasGeneral:
		kind = intentGeneral
	}
	return queryIntent{Kind: kind, Rewrites: shortQueryRewrites(q)}
}

// intentPromptHint 将意图转换为本轮 system prompt 提示；未知意图不注入。
func intentPromptHint(intent queryIntent) string {
	switch intent.Kind {
	case intentGeneral:
		return "## 本轮意图（系统判定）\n本轮是通用问题：先用 search_files 快速确认本地是否有相关资料；" +
			"有强相关素材就以本地资料为准，没有再用通用知识简答，不要引用无关资料。\n"
	case intentProject:
		return "## 本轮意图（系统判定）\n本轮针对本项目：需要事实依据时先调用 search_files 检索，再基于检索结果作答。\n"
	case intentMaterial:
		return "## 本轮意图（系统判定）\n本轮用户提供了一段文本素材，不是创作请求：" +
			"先用其中最有辨识度的短语调用 search_files 检索本地相关文件；有命中就基于命中资料说明相关文件与内容，" +
			"没有命中再如实说明本地没有相关内容；只有用户明确要求续写/扩写/补全设定时才按创作请求处理。\n"
	case intentAmbiguous:
		return "## 本轮意图（系统判定）\n本轮可能存在两种理解：先用一句话说明，再分别简答；若两种答案差异大，先澄清再作答。\n"
	}
	return ""
}

// retrievalQuery 返回用于检索的查询：短查询去掉疑问词，长查询原样返回。
func retrievalQuery(query string) string {
	if rewrites := shortQueryRewrites(query); len(rewrites) > 0 {
		return rewrites[0]
	}
	return query
}

// shortQueryRewrites 短查询改写：剔除疑问/口语前缀与疑问后缀，得到更适合检索的核心表述。
func shortQueryRewrites(query string) []string {
	q := strings.TrimSpace(query)
	if q == "" || utf8.RuneCountInString(q) > shortQueryRuneLimit {
		return nil
	}

	core := q
	for _, prefix := range queryPrefixNoise {
		core = strings.TrimPrefix(core, prefix)
	}
	for _, prefix := range queryInterrogativePrefix {
		core = strings.TrimPrefix(core, prefix)
	}
	for _, suffix := range queryInterrogativeSuffix {
		core = strings.TrimSuffix(core, suffix)
	}
	core = strings.TrimSpace(core)

	if core == "" || core == q || utf8.RuneCountInString(core) < 2 {
		return nil
	}
	return []string{core}
}

// containsAnySignal 判断文本是否包含任一信号词。
func containsAnySignal(text string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(text, signal) {
			return true
		}
	}
	return false
}

// mediaQueryTextRuneLimit 媒体意图的纯文本长度上限（按 rune 计）：
// 超过该长度且不含任何视觉词时，判定为「纯文本/代码/小说片段」，直接切断媒体检索。
const mediaQueryTextRuneLimit = 30

// techTermPattern 连续 ASCII 技术词段（≥2 字符，允许 . _ - 连接，如 vue.js / app.go / ai-2）。
// 与汉字同现时表示「中英混合的技术/文档查询」，不进入媒体（CLIP 图像）检索。
var techTermPattern = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_\-.]{1,}`)

// hasHanChar 判断文本是否含汉字（中英混合技术查询判定用）。
func hasHanChar(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// isMediaQuery 媒体检索意图判定（任务三）。
//
// 背景：长篇小说片段等纯文本查询会命中关键词通道，底部「媒体(N)」展示几十张噪点图。
// 只有明确的视觉意图才允许走媒体（CLIP 图像索引）检索链路：
//   - Query 含视觉特征词（图片/照片/找图/画面/视频/截图...）→ true；
//   - 多行文本/代码片段 → false（明显不是找图）；
//   - 超长（>30 字）且无视觉词 → false（纯文本长篇大论/小说片段）；
//   - 含疑问词（怎么/如何/为什么...）且无视觉词 → false（文本型问句）；
//   - 中英混合（ASCII 技术词 + 汉字）且无视觉词 → false（技术/文档检索，如
//     「Vue前端核心功能迁移步骤」；误放行会经媒体关键词通道命中几十张 vue logo 噪点图）；
//   - 纯 ASCII 短词（beach / beach.jpg）不拦：媒体文件名搜索是合法场景；
//   - 其余短查询（如「海边」「日落」「赛博朋克城市」）→ true，保留相册式主题检索能力。
//
// 空查询返回 false：空查询走「最近媒体」相册流，由 SearchMedia 在该判定之前单独处理。
// 注意：false 只是不走媒体链路，文本检索（FTS/语义）不受影响，不会丢文件搜索能力。
func isMediaQuery(query string) bool {
	q := strings.TrimSpace(query)
	if q == "" {
		return false
	}
	if strings.ContainsAny(q, "\r\n\t") || strings.Contains(q, "```") {
		return false
	}
	if containsAnySignal(strings.ToLower(q), visualQueryKeywords) {
		return true
	}
	// 文本型问句（怎么/如何/为什么...）且无视觉词：判定为文本意图，不触发媒体检索
	if containsAnySignal(q, generalQuestionSignals) {
		return false
	}
	// 含连续 ASCII 技术词且无视觉词：明显是技术/文档检索而非找图
	if techTermPattern.MatchString(q) && hasHanChar(q) {
		return false
	}
	return utf8.RuneCountInString(q) <= mediaQueryTextRuneLimit
}
