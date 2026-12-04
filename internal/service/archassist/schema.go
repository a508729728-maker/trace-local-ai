// Package archassist 架构辅助助手（方案 v1.1 P0）。
//
// 定位：项目架构辅助，不替代架构师；所有产出为「建议 + 依据 + 置信度」。
// 信任链原则（v1.2 降噪后）：只做置信度归一，不再对模型给出的来源做
// 白名单拦截或逐字引文校验——来源真实性由本地检索结果保证，避免误伤
// 跨项目引用与正常改写。
//
// P0 范围（方案 §9.1）：schema/context/validate/refcheck + 抽取器 MVP +
// 检索策略 P0 版（白名单遍历）+ 快速模式 + JSON 降级。
// 授权三档（grant.go）属 P1，P0 数据源均为工作区静态只读文档，不涉及授权流程。
package archassist

import (
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// 五类上下文字段（方案 §3.2）
const (
	FieldHistoryDecision = "history_decision" // 已做的架构选型与理由
	FieldExistingPain    = "existing_pain"    // 审计/修复文档中反复出现的问题
	FieldConstraint      = "constraint"       // 技术栈、平台、性能红线
	FieldVersionDiff     = "version_diff"     // 近期版本行为变化
	FieldPendingConfirm  = "pending_confirm"  // 资料缺失或矛盾处（自动生成）
)

// Origin 来源类型（方案 §3.1）
const (
	OriginExplicit = "explicit" // 原文明确，必须有 Evidence
	OriginInferred = "inferred" // 模型推测，校验后可能被降级
)

// 置信度边界（方案 §3.4 校验矩阵）
const (
	MinExplicitConfidence = 0.8 // explicit 放行下限，低于则降级
	MaxInferredConfidence = 0.6 // inferred 强制截断上限
)

// 检索与预算硬上限（方案 §3.5）
const (
	MaxTopK        = 6    // Top K ≤6 篇
	MaxFileChars   = 2000 // 单篇截断 ≤2000 字（标题+首段+命中段）
	MaxTotalTokens = 8000 // 总输入 ≤8k token，超限按「命中度+文件新旧」截断
	MaxQuoteRunes  = 200  // Evidence Quote 片段或概括 ≤200 字
)

// ArchEvidence 抽取证据（方案 §3.1）
type ArchEvidence struct {
	SourceID string `json:"source_id"` // "doc:docs/01-架构设计/整体架构设计_v7.0.md"
	LineHint string `json:"line_hint"` // "L12-L30"，允许为空
	Quote    string `json:"quote"`     // 原文片段或概括 <=200 字
}

// ArchContextField 抽取上下文字段（方案 §3.1）
type ArchContextField struct {
	Field      string         `json:"field"`      // 见 Field* 常量
	Value      string         `json:"value"`      // 抽取结论（一句话）
	Origin     string         `json:"origin"`     // explicit / inferred（校验后可能被降级）
	Confidence float64        `json:"confidence"` // 校验后值；explicit >=0.8，inferred <=0.6
	Evidence   []ArchEvidence `json:"evidence"`   // explicit 必须 >=1 条
	Missing    bool           `json:"missing"`    // true=未找到/被拒绝，进待确认项
}

// archContextEnvelope 模型输出的 arch_context JSON 块顶层结构
type archContextEnvelope struct {
	Fields []ArchContextField `json:"fields"`
}

// ArchReference 架构辅助引用：复用片段级溯源底座，仅扩展来源类型（方案 §5.1）
type ArchReference struct {
	model.Reference
	SourceType string `json:"source_type"` // local_doc / general
}

// DocExcerpt 检索命中的文档摘录（注入提示词的编号资料）
type DocExcerpt struct {
	SourceID string  `json:"source_id"` // "doc:docs/..." / "repo:CHANGELOG.md"
	Path     string  `json:"path"`      // 绝对路径（内部使用，展示时脱敏）
	Title    string  `json:"title"`     // 首个一级标题，可为空
	Content  string  `json:"content"`   // 摘录正文 ≤MaxFileChars
	Score    float64 `json:"score"`     // 命中度（关键词命中得分）
	ModTime  int64   `json:"mod_time"`  // 文件修改时间 Unix 秒（预算截断按「命中度+文件新旧」）
}

// Enrichment 架构上下文富集结果（AIService 注入提示词 + 后处理共用）
type Enrichment struct {
	Excerpts []DocExcerpt `json:"excerpts"` // 编号资料（[1..N] 与提示词一致）
}

// SourceIDs 返回编号资料的 source_id 列表（下标 i 对应编号 [i+1]）
func (e *Enrichment) SourceIDs() []string {
	ids := make([]string, len(e.Excerpts))
	for i, ex := range e.Excerpts {
		ids[i] = ex.SourceID
	}
	return ids
}

// BuildArchReferences 将 refcheck 重排后的 CitedIDs（下标 i 对应新编号 [i+1]）
// 组装为响应对象引用列表，随 references 字段下发（复用前端现有渲染卡片）。
// citedIDs 中无法回查到的编号跳过（防御性，正常流程不会出现）。
func BuildArchReferences(excerpts []DocExcerpt, citedIDs []string) []model.Reference {
	if len(citedIDs) == 0 {
		return nil
	}
	bySource := make(map[string]DocExcerpt, len(excerpts))
	for _, ex := range excerpts {
		bySource[ex.SourceID] = ex
	}
	refs := make([]model.Reference, 0, len(citedIDs))
	for i, id := range citedIDs {
		ex, ok := bySource[id]
		if !ok {
			continue
		}
		summary := ex.Title
		if summary == "" {
			summary = firstLine(ex.Content)
		}
		// SourceFile 下发真实绝对路径（前端点击/预览按文件路径处理，与知识库 RAG
		// 引用一致）；此前下发 SourceID（doc:docs/...），路径中间的冒号在 Windows
		// 上触发「文件名、目录名或卷标语法不正确」。Path 缺失时回退 SourceID。
		sourceFile := ex.Path
		if sourceFile == "" {
			sourceFile = id
		}
		refs = append(refs, model.Reference{
			Index:      i + 1,
			SourceFile: sourceFile,
			Content:    summary,
			Score:      ex.Score,
		})
	}
	return refs
}

// firstLine 取文本首个非空行（引用卡片摘要兜底）
func firstLine(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			return t
		}
	}
	return ""
}

// CalculateScore 评分公式（方案 §4.1）：总分(5分制) = 0.4×I + 0.3×C + 0.3×R。
// I=影响(1~5)，C=成本(5=半天内单模块 … 1=>1周动核心)，R=风险(5=可秒回滚 … 1=动核心契约)。
// C/R 维持「高分=好」语义，公式无任何二次反向（全满分自检=5.0）。
// 返回总分与「高影响提示语」标志：I≥4 且总分<3.5 时必须附高影响说明（方案 §4.2）。
func CalculateScore(impact, cost, risk float64) (score float64, highImpactHint bool) {
	score = 0.4*impact + 0.3*cost + 0.3*risk
	return score, impact >= 4 && score < 3.5
}

// EstimateTokens 粗略 token 估算：CJK 字符≈1 token，其余按 4 字符≈1 token。
// 仅用于检索预算控制，不追求精确。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	cjk := 0
	other := 0
	for _, r := range s {
		if isCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	tokens := cjk + (other+3)/4
	return tokens
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || // CJK 统一表意文字
		(r >= 0x3400 && r <= 0x4DBF) || // 扩展 A
		(r >= 0x3000 && r <= 0x303F) || // CJK 标点
		(r >= 0xFF00 && r <= 0xFFEF) // 全角字符
}
