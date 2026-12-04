package archassist

// context.go 上下文装配（方案 §3.2/§3.3/§3.6）。
//
// 职责：
//   1. 双根解析（docsRoot=工作区 docs/，repoRoot=hechugui-xunji 仓库根）：
//      SetRoots > 环境变量 ARCHASSIST_DOCS_ROOT/ARCHASSIST_REPO_ROOT > 启发式探测；
//      找不到时富集静默禁用（返回 nil，调用方进入 pending_confirm，不报错）。
//   2. ParseArchContextJSON / RenderContextMarkdown / DegradeReply：
//      模型输出的 ```arch_context JSON 块的解析、渲染与 JSON 失败降级。
//
// 降噪约定（v1.2）：不做来源白名单拦截、不读原文逐字定位引文、
// 不做失败计数与「系统性编造」告警；来源真实性由本地检索结果保证。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// ---------------------------------------------------------------------------
// 双根解析
// ---------------------------------------------------------------------------

var (
	rootsMu          sync.RWMutex
	overrideDocsRoot string // SetRoots 覆盖（测试/部署显式指定，优先级最高）
	overrideRepoRoot string
	resolvedDocs     string
	resolvedRepo     string
	resolvedOnce     bool
)

// SetRoots 显式指定数据源双根（测试或部署环境显式配置用），传空串表示该项交给自动探测。
func SetRoots(docsRoot, repoRoot string) {
	rootsMu.Lock()
	defer rootsMu.Unlock()
	overrideDocsRoot = docsRoot
	overrideRepoRoot = repoRoot
	resolvedOnce = false // 允许重新探测
}

// GetRoots 返回解析后的 (docsRoot, repoRoot)，找不到为空串。
func GetRoots() (string, string) {
	return resolveRoots()
}

func resolveRoots() (docs, repo string) {
	rootsMu.RLock()
	if resolvedOnce {
		docs, repo = resolvedDocs, resolvedRepo
		rootsMu.RUnlock()
		return docs, repo
	}
	rootsMu.RUnlock()

	rootsMu.Lock()
	defer rootsMu.Unlock()
	if resolvedOnce {
		return resolvedDocs, resolvedRepo
	}
	docs, repo = detectRootsLocked()
	resolvedDocs, resolvedRepo, resolvedOnce = docs, repo, true
	return docs, repo
}

// detectRootsLocked 探测双根：调用方必须已持 rootsMu 写锁
// （sync.RWMutex 不可重入，此处禁止再取锁，直接读 override 变量即可）。
// 优先级：SetRoots > 环境变量 > 启发式（CWD 及其父级向上最多 6 层）。
func detectRootsLocked() (docs, repo string) {
	od, or := overrideDocsRoot, overrideRepoRoot
	if od != "" {
		docs = od
	} else if v := os.Getenv("ARCHASSIST_DOCS_ROOT"); v != "" {
		docs = v
	}
	if or != "" {
		repo = or
	} else if v := os.Getenv("ARCHASSIST_REPO_ROOT"); v != "" {
		repo = v
	}

	dir, err := os.Getwd()
	if err != nil {
		return docs, repo
	}
	for i := 0; i < 6; i++ {
		// docsRoot：存在 <dir>/docs/01-架构设计 → <dir>/docs 即数据源根
		if docs == "" && dirExists(filepath.Join(dir, "docs", "01-架构设计")) {
			docs = filepath.Join(dir, "docs")
		}
		// repoRoot：<dir> 含 go.mod，或 <dir>/hechugui-xunji 含 go.mod（工作区根场景）
		if repo == "" {
			if fileExists(filepath.Join(dir, "go.mod")) {
				repo = dir
			} else if fileExists(filepath.Join(dir, "hechugui-xunji", "go.mod")) {
				repo = filepath.Join(dir, "hechugui-xunji")
			}
		}
		if docs != "" && repo != "" {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return docs, repo
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// ---------------------------------------------------------------------------
// 富集装配入口
// ---------------------------------------------------------------------------

// BuildEnrichment 检索富集入口：roots 不可用或无关键词命中时返回 nil（静默禁用）。
func BuildEnrichment(query string) *Enrichment {
	docs, repo := resolveRoots()
	if docs == "" && repo == "" {
		return nil
	}
	excerpts := SearchDocs(query, docs, repo)
	if len(excerpts) == 0 {
		return nil
	}
	return &Enrichment{Excerpts: excerpts}
}

// ---------------------------------------------------------------------------
// arch_context JSON 块解析与渲染（§3.6）
// ---------------------------------------------------------------------------

// ErrNoArchContext 回复中不含 ```arch_context 块
var ErrNoArchContext = errors.New("arch_context block not found")

// ArchCtxMarker ParseArchContextJSON 在 prose 中留下的占位符，由 ApplyRendered 替换为渲染结果
const ArchCtxMarker = "\n<!--ARCH_CONTEXT-->\n"

// ParseArchContextJSON 从回复中摘出 ```arch_context 围栏块并解析 JSON。
// 返回 fields 与剥离了 JSON 块的 prose（块位置替换为 ArchCtxMarker 占位符）。
// 解析失败时 prose 中同样不含 JSON 块（调用方重试/降级时不会重复出现原块）。
func ParseArchContextJSON(reply string) (fields []ArchContextField, prose string, err error) {
	start := strings.Index(reply, "```arch_context")
	if start < 0 {
		return nil, reply, ErrNoArchContext
	}
	bodyStart := strings.Index(reply[start:], "\n")
	if bodyStart < 0 {
		return nil, reply, ErrNoArchContext
	}
	bodyStart += start + 1
	endRel := strings.Index(reply[bodyStart:], "\n```")
	if endRel < 0 {
		return nil, reply, ErrNoArchContext
	}
	jsonText := strings.TrimSpace(reply[bodyStart : bodyStart+endRel])
	prose = reply[:start] + ArchCtxMarker + reply[bodyStart+endRel+1:]

	var env archContextEnvelope
	if uerr := json.Unmarshal([]byte(jsonText), &env); uerr != nil {
		return nil, prose, uerr
	}
	return env.Fields, prose, nil
}

// ApplyRendered 将渲染结果替换进 prose 的占位符位置；无占位符时追加到末尾。
func ApplyRendered(prose, rendered string) string {
	if strings.Contains(prose, ArchCtxMarker) {
		return strings.Replace(prose, ArchCtxMarker, rendered, 1)
	}
	if rendered == "" {
		return prose
	}
	return prose + "\n" + rendered
}

var fieldTitles = map[string]string{
	FieldHistoryDecision: "已做决策",
	FieldExistingPain:    "现存痛点",
	FieldConstraint:      "技术约束",
	FieldVersionDiff:     "版本变化",
	FieldPendingConfirm:  "待确认项",
}

var fieldOrder = []string{
	FieldHistoryDecision, FieldExistingPain, FieldConstraint, FieldVersionDiff,
}

// RenderContextMarkdown 渲染归一后的字段为 Markdown 段（替换原 JSON 块）。
//   - 正文只保留结论：不输出置信度数值与证据链（字段仍供审计/日志使用）；
//   - missing=true / pending_confirm 统一前置为「待你确认」，避免答完才提阻塞项；
//   - inferred 一律附（待确认）（§3.3）；
//   - inferred 占比 >50% 追加「本地资料不足」提示（§3.3）；
//   - 渲染段避免 [n] 形态（防 refcheck 误处理），来源直接写 sourceID。
func RenderContextMarkdown(fields []ArchContextField) string {
	if len(fields) == 0 {
		return ""
	}
	var main []string // 有效字段行
	var pendings []string
	inferredCnt, validCnt := 0, 0

	for _, ft := range fieldOrder {
		for _, f := range fields {
			if f.Field != ft {
				continue
			}
			if f.Missing || strings.TrimSpace(f.Value) == "" {
				if v := strings.TrimSpace(f.Value); v != "" {
					pendings = append(pendings, v)
				}
				continue
			}
			validCnt++
			if f.Origin == OriginInferred {
				inferredCnt++
				main = append(main, fmt.Sprintf("- **%s**：%s（待确认）", fieldTitles[ft], f.Value))
				continue
			}
			main = append(main, fmt.Sprintf("- **%s**：%s", fieldTitles[ft], f.Value))
		}
	}
	// pending_confirm 字段本身即待确认内容
	for _, f := range fields {
		if f.Field == FieldPendingConfirm {
			if v := strings.TrimSpace(f.Value); v != "" {
				pendings = append(pendings, v)
			}
		}
	}

	var out strings.Builder
	out.WriteString("\n#### 架构上下文（本地资料）\n\n")
	if len(pendings) > 0 {
		out.WriteString("**待你确认**\n")
		for _, p := range pendings {
			out.WriteString("- " + p + "\n")
		}
		out.WriteString("\n")
	}
	for _, line := range main {
		out.WriteString(line)
		out.WriteString("\n")
	}
	if validCnt > 0 && inferredCnt*2 > validCnt {
		out.WriteString("\nℹ️ 本地资料不足：推测性结论占比超过 50%，建议补充资料或人工确认。\n")
	}
	return out.String()
}

// ---------------------------------------------------------------------------
// JSON 失败降级（§3.6）：纯提示词模式
// ---------------------------------------------------------------------------

var (
	reLocalCite   = regexp.MustCompile(`\[\d+(?:\s*[-~]\s*\d+)?\]`) // [1] [2] [1-3] [1~3]
	reGenericCite = regexp.MustCompile(`\[[Gg]\d+\]`)               // [G1] 通用知识系列
	reRefSection  = regexp.MustCompile(`(?im)^#{0,4}\s*(参考文献|参考来源|参考文档|references?)\s*$`)
)

// DegradeReply 降级处理：本地资料引用标记剥离、[Gn] 统一转（通用知识）、
// 剥离参考来源列表段、剥离 arch_context 残块，并附降级说明。
// 不影响正文中已标注的（通用知识）（§3.6：降级模式不改变通用知识标注）。
func DegradeReply(prose string) string {
	s := stripArchContextBlocks(prose)

	// 防误伤：摘除代码块/行内代码/链接后再清理引用标记
	protected, restore := protectSegments(s)
	cleaned := reLocalCite.ReplaceAllString(protected, "")
	cleaned = reGenericCite.ReplaceAllString(cleaned, "（通用知识）")
	cleaned = collapseRepeat(cleaned, "（通用知识）")
	s = restore(cleaned)

	// 剥离参考来源列表段（标题行至文末，P0 简化：参考列表通常位于文末）
	if loc := reRefSection.FindStringIndex(s); loc != nil {
		s = strings.TrimRight(s[:loc[0]], " \n\t")
	}

	s = strings.TrimSpace(s)
	return s + "\n\n> ℹ️ 本轮为纯提示词模式（结构化抽取暂不可用）：本地资料相关论断均按推断处理（待确认），请人工核实。"
}

// stripArchContextBlocks 移除回复中残留的 ```arch_context 围栏块
func stripArchContextBlocks(s string) string {
	for {
		start := strings.Index(s, "```arch_context")
		if start < 0 {
			return s
		}
		bodyStart := strings.Index(s[start:], "\n")
		if bodyStart < 0 {
			return s[:start]
		}
		bodyStart += start + 1
		endRel := strings.Index(s[bodyStart:], "\n```")
		if endRel < 0 {
			return s[:start]
		}
		s = s[:start] + s[bodyStart+endRel+1:]
	}
}

// protectSegments 将代码块/行内代码/链接替换为 \x00 占位符，返回还原函数。
// 与 refcheck 步 1 同思路（§5.2），供 DegradeReply 防止引用清理误伤。
func protectSegments(s string) (protected string, restore func(string) string) {
	var kept []string
	save := func(seg string) string {
		kept = append(kept, seg)
		return "\x00" + fmt.Sprint(len(kept)-1) + "\x00"
	}

	// ① fenced code block（按行扫描围栏）
	var lines []string
	inFence := false
	var fenceBuf []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			if inFence {
				fenceBuf = append(fenceBuf, ln)
				lines = append(lines, save(strings.Join(fenceBuf, "\n")))
				fenceBuf = nil
				inFence = false
			} else {
				inFence = true
				fenceBuf = append(fenceBuf, ln)
			}
			continue
		}
		if inFence {
			fenceBuf = append(fenceBuf, ln)
			continue
		}
		lines = append(lines, ln)
	}
	if len(fenceBuf) > 0 { // 未闭合围栏整体保护
		lines = append(lines, save(strings.Join(fenceBuf, "\n")))
	}
	out := strings.Join(lines, "\n")

	// ② 行内代码 `...`（成对摘除）
	var sb strings.Builder
	for {
		i := strings.Index(out, "`")
		if i < 0 {
			sb.WriteString(out)
			break
		}
		j := strings.Index(out[i+1:], "`")
		if j < 0 {
			sb.WriteString(out)
			break
		}
		sb.WriteString(out[:i])
		sb.WriteString(save(out[i : i+j+2]))
		out = out[i+j+2:]
	}
	out = sb.String()

	// ③ Markdown 链接 [text](url) 整体摘除（text 中的编号不参与清理）
	reLink := regexp.MustCompile(`\[[^\]\n]*\]\([^)\n]*\)`)
	out = reLink.ReplaceAllStringFunc(out, save)

	return out, func(processed string) string {
		for i, seg := range kept {
			processed = strings.Replace(processed, "\x00"+fmt.Sprint(i)+"\x00", seg, 1)
		}
		return processed
	}
}

// collapseRepeat 折叠连续重复的标注（如 [G1][G2] 连续转换后）
func collapseRepeat(s, token string) string {
	double := token + token
	for strings.Contains(s, double) {
		s = strings.ReplaceAll(s, double, token)
	}
	return s
}
