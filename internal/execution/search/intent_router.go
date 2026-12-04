package search

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// IntentRouter 搜索意图路由器（智能化阶梯一，纯本地规则引擎）。
//
// 设计铁律（《最终方案.txt》阶段三阶梯一 + 整体架构 v8.0 智能化原则）：
//  1. 纯本地规则：仅预编译正则 + 前缀匹配，零网络 / 零 IO / 零大模型调用，单次判定 ≤1ms；
//     坚决禁止用本地大模型做意图路由（意图识别只允许轻量云端小模型或本地规则，本实现取后者）。
//  2. 高精确、宁漏勿错：只识别确定性极高的 URL / 本地路径；识别不了的一律 Unknown，
//     回落现状两路融合搜索，绝不冒进改路由。
//  3. 失败即回落：任何异常（含潜在 panic）都返回 Unknown，搜索主链路行为与接入前完全一致。
//  4. 润物细无声：动作动词在阶梯一仅"打标"不执行（动作执行属阶梯三 Function Calling），
//     不改变路由，只为后续 FC 编排提供可观测的意图信号。
//
// 路由语义：
//   - IntentURL / IntentPath → SkipSemantic=true：语义向量对网址/路径无意义，
//     跳过智能工坊交互（不 SetSearching、不打断向量索引，复用 P2-11 保护），走纯 FTS5 + 插件聚合；
//   - IntentAction / IntentUnknown → SkipSemantic=false：回落现状两路融合搜索；
//   - IntentAI / IntentQuestion（v2.0）：用户侧搜索不再跑本地 FTS——问答类查询在文件索引里
//     必然零命中，只会拖出「下面空状态、上面转圈圈」，直接返回空文件结果 + intent 标记，
//     由统一搜索框前端据此直接拉起 AI 面板；AI 助手内部降级检索（携带 TraceID）不受影响。

// Intent 搜索意图类别
type Intent int

const (
	// IntentUnknown 未识别意图（含识别失败）→ 默认两路融合搜索（现状，安全回落）
	IntentUnknown Intent = iota
	// IntentURL 网址意图：http(s)://、www.、裸域名、localhost/IPv4
	IntentURL
	// IntentPath 本地路径意图：盘符路径、UNC、POSIX 绝对路径、~ 家目录
	IntentPath
	// IntentCitation 出处/引文意图：找某段文字/引文的来源，
	// 语义泛化必然引入跨领域噪声，强制 SkipSemantic 只走精确字面匹配（宁可 0 条）。
	IntentCitation
	// IntentAction 动作动词意图：阶梯一只打标（SkipSemantic=false），阶梯三 FC 接管执行
	IntentAction
	// IntentQuestion 自然语言问句意图：交由 AI 助手回答（阶梯三 Function Calling）
	IntentQuestion
	// IntentAI 智能分流意图：硬疑问词（无论多短）/长句 → 用户侧不跑本地 FTS，
	// 返回空文件结果 + intent=ai 标记，前端直接拉起 AI 面板（v2.0）
	IntentAI
)

// String 意图的可读名称（日志 / 指标用）
func (i Intent) String() string {
	switch i {
	case IntentURL:
		return "url"
	case IntentPath:
		return "path"
	case IntentCitation:
		return "citation"
	case IntentAction:
		return "action"
	case IntentQuestion:
		return "question"
	case IntentAI:
		return "ai"
	default:
		return "unknown"
	}
}

// IntentResult 意图判定结果
type IntentResult struct {
	Intent       Intent
	Reason       string // 命中规则的可读说明（命中哪个正则/前缀，便于日志定位）
	SkipSemantic bool   // 是否跳过语义（仅 URL/Path 为 true）
}

// 预编译规则（包级单例，固定字面量 MustCompile，无外部输入，init 安全）
var (
	// 出处/引文意图：整段文字找来源。语义向量对"找原文出处"无意义，
	// 只会把文学描写泛化到无关文档，命中后强制走精确字面匹配。
	intentCitationRE = regexp.MustCompile(`(?i)(出自(哪里|哪本书|哪篇文章|何处)|求出处|出处(是|在)|引自|哪篇文章(里|中)|哪本书(里|中)|原文(出自|来自)|where\s+is\s+this\s+from|source\s+of\s+this)`)

	// 带显式 scheme：http://、https://、ftp://（大小写不敏感），后随任意非空白字符
	intentSchemeRE = regexp.MustCompile(`^(?i:https?|ftp)://\S+$`)
	// www. 前缀（大小写不敏感），可带端口与路径
	intentWWWRE = regexp.MustCompile(`^(?i:www)\.[^\s/\\]+(?::\d{1,5})?(?:/\S*)?$`)
	// 裸域名：全 ASCII 点分段 + 纯字母 TLD（2~24 位），可带端口/路径；
	// 字符集本身排除中文、空格、反斜杠、下划线（域名不允许下划线，文件名常用 → 降低误判）
	intentBareDomainRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.[a-z]{2,24}(?::\d{1,5})?(?:/\S*)?$`)
	// localhost / IPv4 回环（可带端口/路径）
	intentLoopbackRE = regexp.MustCompile(`^(?:127\.0\.0\.1|localhost)(?::\d{1,5})?(?:/\S*)?$`)
	// Windows 盘符路径：X:\ 或 X:/
	intentDriveRE = regexp.MustCompile(`^[a-zA-Z]:[\\/]`)
	// UNC 网络路径：\\server\share（Go 字符串中 \\ 匹配一个反斜杠，四个 \\\\ 匹配两个）
	intentUNCRE = regexp.MustCompile(`^\\{2}[^\\/]+`)
	// POSIX 绝对路径：/home/...（URL scheme 已先行匹配，此处不会误吞 http://）
	intentPOSIXRE = regexp.MustCompile(`^/[^/]`)
	// ~ 家目录：~/ 或 ~\
	intentTildeRE = regexp.MustCompile(`^~[\\/]`)
)

// 裸域名可信 TLD 白名单（防把 report.txt / v1.0 这类带点文件名误判成网址；
// 命中白名单才认域名，宁漏勿错——非常见 TLD 一律走 Unknown 融合搜索）
var intentTrustedTLDs = map[string]struct{}{
	"com": {}, "net": {}, "org": {}, "cn": {}, "edu": {}, "gov": {},
	"io": {}, "co": {}, "me": {}, "info": {}, "top": {}, "xyz": {},
	"cc": {}, "club": {}, "shop": {}, "store": {}, "site": {}, "online": {},
	"wang": {}, "tv": {}, "app": {}, "dev": {}, "ai": {}, "cloud": {},
}

// 动作动词前缀（纯字符串前缀匹配，比正则更快；顺序即优先级）。
// 命中后阶梯一不执行动作（无 FC 执行器），仅打标，路由仍回落融合搜索。
var intentActionPrefixes = []string{
	"打开所在文件夹", "打开所在目录", "打开文件夹", "打开文件",
	"帮我找一下", "帮我找", "帮我搜一下", "帮我搜", "帮我打开",
	"搜索一下", "搜一下", "搜索", "搜一搜",
	"查找一下", "查找", "查一下", "查下",
	"找一下", "找下", "找到",
	"打开", "开启", "启动", "运行", "执行",
	"定位", "前往", "跳转到", "跳转",
	"删除", "删掉", "清理", "清空",
}

// intentQuestionMarkers 自然语言问句标记（纯字符串包含匹配，零正则开销）。
// 命中即视为「提问」而非「关键词搜索」，由统一搜索框路由到 AI 助手回答。
// 宁漏勿错：只收录确定性高的疑问词/请求词，普通关键词不会命中。
var intentQuestionMarkers = []string{
	"怎么", "如何", "为什么", "为何", "是什么", "什么是", "怎么办",
	"多少", "哪些", "哪个", "哪种", "是否", "能否", "能不能", "可不可以",
	"可以吗", "有没有", "请问", "帮我写", "帮我总结", "帮我翻译", "帮我润色",
	"帮我解释", "帮我分析", "总结一下", "解释一下", "介绍一下", "翻译一下",
	"润色一下", "分析一下", "有什么区别", "有什么不同", "是什么原因",
}

// intentQuestionEnglishMarkers 英文问句标记（小写匹配）
var intentQuestionEnglishMarkers = []string{
	"how to ", "what is ", "what are ", "why ", "how do ", "how can ", "how does ",
}

// intentFileExtRE 常见文件名扩展名形态：命中且无问号时按「文件名搜索」处理，
// 避免「怎么使用.docx」这类文件名被疑问词误判为提问。
var intentFileExtRE = regexp.MustCompile(`(?i)\.[a-z0-9]{1,8}$`)

// 智能分流阈值（按字符数计，中文一字一词，不能用 len 的字节数）。
const (
	intentAIQuestionMinRunes = 6  // 含疑问词/虚词时：字符数 > 6
	intentAILongQueryRunes   = 10 // 无明显句式特征时：仅长句判定，字符数 > 10
)

// intentAIHardMarkers 硬疑问词（v2.0）：命中即判 IntentAI，不受任何长度门槛约束。
// 用户敲下「怎么」两个字也是在提问——v1.0 的 n<=6 门槛把「怎么设计架构」这类短问句
// 塞进了 FTS 关键词搜索，必然零命中还拖慢响应。「为什么/是什么/什么是/怎么办/怎么样」
// 均被「什么/怎么」子串覆盖，「为何」单独收录。
var intentAIHardMarkers = []string{
	"怎么", "如何", "什么", "为什么", "为何",
}

// intentAIQuestionMarkers 软疑问/请求标记：无句式特征时需配合长度门槛防误伤
// （单词「介绍」「总结」本身是常见文件名关键词，短查询仍按普通搜索）。
var intentAIQuestionMarkers = []string{
	"帮我", "总结", "介绍",
}

// intentAIPhraseMarkers 自然语言句式虚词：出现即说明是句子而非关键词组合，
// 例如「极飞科技的年度报告」中的「的」。短查询（如「我的文档」）仍按搜索处理。
// 疑问语气词（吗/呢）交给 looksLikeQuestion 兜底，避免抢走 IntentQuestion 语义。
var intentAIPhraseMarkers = []string{
	"的", "地", "得", "了",
}

// looksLikeAIIntent 智能分流判定（v2.0 修正门槛顺序）：
//   - 硬疑问词（怎么/如何/什么/为什么/为何）命中即判 AI，零长度门槛——
//     v1.0 缺陷：n<=6 短路在疑问词检查之前，6 字的「怎么设计架构」被塞进本地搜索；
//   - 软标记（帮我/总结/介绍）与句式虚词（的/地/得/了）仍需超过长度门槛，
//     防止「我的文档」这类短关键词被误伤；
//   - 文件名形态（如「怎么使用.docx」）优先按搜索处理，不误判。
func looksLikeAIIntent(q string) bool {
	if intentFileExtRE.MatchString(q) {
		return false
	}
	n := utf8.RuneCountInString(q)
	if n > intentAILongQueryRunes {
		return true
	}
	// 硬疑问词：零门槛直通 AI（检查必须先于长度门槛，顺序不能颠倒）
	for _, marker := range intentAIHardMarkers {
		if strings.Contains(q, marker) {
			return true
		}
	}
	if n <= intentAIQuestionMinRunes {
		return false
	}
	for _, marker := range intentAIQuestionMarkers {
		if strings.Contains(q, marker) {
			return true
		}
	}
	// 句式虚词：9 字的「极飞科技的年度报告」这类自然语言短语也应交给 AI
	for _, marker := range intentAIPhraseMarkers {
		if strings.Contains(q, marker) {
			return true
		}
	}
	return false
}

// looksLikeQuestion 判断是否为自然语言问句（纯本地字符串判定）。
func looksLikeQuestion(q string) bool {
	// 以问号结尾 → 提问（中英文问号）
	if strings.HasSuffix(q, "?") || strings.HasSuffix(q, "？") {
		return true
	}
	// 疑问语气结尾 → 提问
	if strings.HasSuffix(q, "吗") || strings.HasSuffix(q, "呢") {
		return true
	}
	// 文件名形态优先按搜索处理（如「怎么使用.docx」）
	if intentFileExtRE.MatchString(q) {
		return false
	}
	for _, marker := range intentQuestionMarkers {
		if strings.Contains(q, marker) {
			return true
		}
	}
	lower := strings.ToLower(q)
	for _, marker := range intentQuestionEnglishMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// IntentRouter 意图路由器（无状态，零值不可用，请用 NewIntentRouter 构造）
type IntentRouter struct{}

// NewIntentRouter 创建意图路由器
func NewIntentRouter() *IntentRouter {
	return &IntentRouter{}
}

// Classify 对原始查询做意图判定。必须在 1ms 内返回，永不 panic（异常回落 Unknown）。
func (r *IntentRouter) Classify(rawQuery string) (result IntentResult) {
	// 失败回落铁律：规则引擎理论上无 panic 点，仍兜底确保任何意外都不改搜索主链路行为
	defer func() {
		if rec := recover(); rec != nil {
			result = IntentResult{Intent: IntentUnknown, Reason: "classify panic, fallback", SkipSemantic: false}
		}
	}()

	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return IntentResult{Intent: IntentUnknown, Reason: "empty query", SkipSemantic: false}
	}

	// ① 动作动词优先：中文动作前缀（如"打开 D:\报告"是动作语义而非裸路径，
	// 阶梯一不执行动作，回落融合反而能把目标文件搜出来）
	for _, prefix := range intentActionPrefixes {
		if strings.HasPrefix(q, prefix) {
			return IntentResult{Intent: IntentAction, Reason: "action prefix: " + prefix, SkipSemantic: false}
		}
	}

	// ② 网址意图
	if intentSchemeRE.MatchString(q) {
		return IntentResult{Intent: IntentURL, Reason: "url with scheme", SkipSemantic: true}
	}
	if intentWWWRE.MatchString(q) {
		return IntentResult{Intent: IntentURL, Reason: "url www prefix", SkipSemantic: true}
	}
	if intentLoopbackRE.MatchString(q) {
		return IntentResult{Intent: IntentURL, Reason: "url loopback host", SkipSemantic: true}
	}
	if intentBareDomainRE.MatchString(q) && bareDomainTLDTrusted(q) {
		return IntentResult{Intent: IntentURL, Reason: "url bare domain", SkipSemantic: true}
	}

	// ③ 本地路径意图
	if intentDriveRE.MatchString(q) {
		return IntentResult{Intent: IntentPath, Reason: "path windows drive", SkipSemantic: true}
	}
	if intentUNCRE.MatchString(q) {
		return IntentResult{Intent: IntentPath, Reason: "path unc", SkipSemantic: true}
	}
	if intentTildeRE.MatchString(q) {
		return IntentResult{Intent: IntentPath, Reason: "path home tilde", SkipSemantic: true}
	}
	if intentPOSIXRE.MatchString(q) {
		return IntentResult{Intent: IntentPath, Reason: "path posix absolute", SkipSemantic: true}
	}

	// ③.5 出处/引文意图：必须早于 ④ 的 AI 长句分流——"这段文字出自哪里"本身是长句，
	// 若先判 AI 就永远走不到精确匹配；此处 SkipSemantic 只保留 FTS5 字面命中。
	if intentCitationRE.MatchString(q) {
		return IntentResult{Intent: IntentCitation, Reason: "citation: excerpt source lookup", SkipSemantic: true}
	}

	// ④ 智能分流：长句 / 疑问长句 → AI（本地搜索照常先出结果，前端据此自动展开 AI 面板）
	if looksLikeAIIntent(q) {
		return IntentResult{Intent: IntentAI, Reason: "ai: long query or question marker", SkipSemantic: false}
	}

	// ⑤ 自然语言问句意图（短问句兜底）：交给 AI 助手回答（SkipSemantic=false，不影响搜索主链路）
	if looksLikeQuestion(q) {
		return IntentResult{Intent: IntentQuestion, Reason: "question marker", SkipSemantic: false}
	}

	// ⑥ 未识别 → 默认两路融合（现状）
	return IntentResult{Intent: IntentUnknown, Reason: "no rule matched", SkipSemantic: false}
}

// bareDomainTLDTrusted 从裸域名查询中取出 TLD（末个点之后、端口/路径之前）并校验白名单。
// 调用前提：已通过 intentBareDomainRE 字符集与形态校验。
func bareDomainTLDTrusted(q string) bool {
	host := q
	if i := strings.IndexAny(host, ":/"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, "."); i >= 0 && i+1 < len(host) {
		tld := strings.ToLower(host[i+1:])
		_, ok := intentTrustedTLDs[tld]
		return ok
	}
	return false
}

// StripActionPrefix 去掉查询开头的动作动词，返回实际检索词（供插件聚合查询使用）。
// 例："打开淘宝" → "淘宝"；"帮我找一下 周报" → "周报"。
// 剥离后为空（如"打开文件夹"）时返回空串，调用方应保留原查询。
func StripActionPrefix(rawQuery string) string {
	q := strings.TrimSpace(rawQuery)
	for _, prefix := range intentActionPrefixes {
		if !strings.HasPrefix(q, prefix) {
			continue
		}
		return strings.TrimSpace(strings.TrimPrefix(q, prefix))
	}
	return q
}
