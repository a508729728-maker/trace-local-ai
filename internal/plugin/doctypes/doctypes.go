// Package doctypes 文档扩展名注册表（办公文档扩展名的单一事实来源）。
//
// 背景：办公文档扩展名白名单此前散落在 extract.IsOfficeDocExt、embedrules.indexableExts、
// vector.filePriority、vector.doc_refresh.isLargeDocPath、extract.ExtractOutline 等多处，
// 已发生过漂移：xlsx/pptx 早被正文提取链路支持，但 doc_refresh 只重建 .pdf/.docx，
// 存量降级向量永远修不回来。收敛为一张表后，新增/删除扩展名只需改这里一次。
//
// 依赖方向：本包只依赖标准库，位于 internal/plugin 下；主进程侧（embedrules）与
// vector 插件侧（extract/vector/rag）均可直接引用，不会形成循环依赖。
//
// 扩展名口径：统一小写且带点（".pdf"）；查表时仅做 strings.ToLower，
// 因此无扩展名（""）或缺点裸名（"pdf"）一律返回 false，与历史判定一致。
package doctypes

import "strings"

// Kind 文档扩展名对应的消费方能力位，一个扩展名可同时被多个消费方支持。
type Kind uint8

const (
	// Extract 正文提取（PDF / OOXML / ODF / WPS 三件套 / 老二进制 Office）
	Extract Kind = 1 << iota
	// Outline 内置大纲提取（PDF 页目录 / DOCX heading / PPTX 幻灯片标题）
	Outline
	// Chunk 切片正文上报（检索命中后的正文回填）
	Chunk
	// Refresh 存量降级向量后台重建
	Refresh
)

// registry 扩展名 → 能力位。Refresh 覆盖全部 Extract 扩展名（防漂移单测锁定）。
var registry = map[string]Kind{
	// 全能力：正文提取 + 大纲 + 切片上报 + 存量重建
	".pdf":  Extract | Outline | Chunk | Refresh,
	".docx": Extract | Outline | Chunk | Refresh,
	".pptx": Extract | Outline | Chunk | Refresh,
	// 正文提取 + 切片上报 + 存量重建（无内置大纲提取实现）
	".xlsx": Extract | Chunk | Refresh,
	".doc":  Extract | Chunk | Refresh,
	".xls":  Extract | Chunk | Refresh,
	".ppt":  Extract | Chunk | Refresh,
	".rtf":  Extract | Chunk | Refresh,
	".wps":  Extract | Chunk | Refresh,
	".et":   Extract | Chunk | Refresh,
	".dps":  Extract | Chunk | Refresh,
	".odt":  Extract | Chunk | Refresh,
	".ods":  Extract | Chunk | Refresh,
	".odp":  Extract | Chunk | Refresh,
}

// supports 统一查表入口：扩展名小写后精确匹配，不做缺点补全（保持原语义）。
func supports(kind Kind, ext string) bool {
	return registry[strings.ToLower(ext)]&kind != 0
}

// SupportsExtract 该扩展名是否支持正文提取。
func SupportsExtract(ext string) bool { return supports(Extract, ext) }

// SupportsOutline 该扩展名是否支持内置大纲提取。
func SupportsOutline(ext string) bool { return supports(Outline, ext) }

// SupportsChunk 该扩展名是否需要上报切片正文。
func SupportsChunk(ext string) bool { return supports(Chunk, ext) }

// SupportsRefresh 该扩展名是否纳入存量降级向量后台重建。
// 必须覆盖全部 SupportsExtract 的扩展名：正文提取支持而重建不覆盖即会出现"存量永远修不回来"。
func SupportsRefresh(ext string) bool { return supports(Refresh, ext) }

// Registry 返回注册表快照（key 小写带点），供测试遍历与一致性校验。
// 返回副本，避免调用方误改全局注册表。
func Registry() map[string]Kind {
	out := make(map[string]Kind, len(registry))
	for ext, kinds := range registry {
		out[ext] = kinds
	}
	return out
}
