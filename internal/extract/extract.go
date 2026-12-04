// Package extract 办公文档正文提取契约层：哨兵错误、提取状态、格式判定、OCR 函数类型、体积上限。
//
// 依赖方向：extract 不依赖 embed / rag；embed 与 rag 依赖 extract。
// 本包由 internal/plugin/impl/vector/embed 的提取层抽离而来，解析器按迁移步骤陆续并入。
// embed 侧保留同名别名与薄包装，保证 errors.Is / 类型断言 / 常量取值与迁移前完全一致。
package extract

import (
	"errors"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin/doctypes"
)

// MaxOfficeDocRawBytes 办公文档原始体积闸（与既有 PDF/DOCX 200MB 对齐）。
const MaxOfficeDocRawBytes = 200 * 1024 * 1024

// 正文提取状态（写入文件元数据 extract_status，供前端提示与排查）
const (
	ExtractStatusOK           = "ok"
	ExtractStatusFilenameOnly = "filename_only"
	ExtractStatusEncrypted    = "encrypted"
	ExtractStatusParseFailed  = "parse_failed"
)

// 哨兵错误：调用方用 errors.Is 判定日志级别与是否重试。
var (
	// ErrDocFilenameOnly 设计上无正文可提取（旧版 WPS 等未能识别的容器）：只按文件名索引
	ErrDocFilenameOnly = errors.New("legacy binary office document (filename-only)")
	// ErrDocEncrypted 加密文档（OOXML 加密包本质是 OLE 容器）
	ErrDocEncrypted = errors.New("document is encrypted")
	// ErrDocNoText 可解析但无正文（扫描版 PDF、空表格等）：按文件名索引
	ErrDocNoText = errors.New("no extractable text")
	// ErrDocTooLarge 超过原始体积闸或解压总量闸
	ErrDocTooLarge = errors.New("document exceeds size cap")
	// ErrNotPDF 非 PDF 文件调用了页级流式提取接口
	ErrNotPDF = errors.New("not a pdf document")
)

// IsOfficeDocExt 是否为本轮支持正文提取的办公文档扩展名。
//
// 白名单唯一来源是 internal/plugin/doctypes 的 Extract 能力位（与 embedrules 可索引
// 白名单共用同一张表），此处仅保留函数名兼容既有调用方。
func IsOfficeDocExt(ext string) bool {
	return doctypes.SupportsExtract(ext)
}

// IsFilenameOnlyError 该错误是否代表"按文件名索引即可"（不是失败，不重试、不打 Warn）。
func IsFilenameOnlyError(err error) bool {
	return errors.Is(err, ErrDocFilenameOnly) || errors.Is(err, ErrDocNoText)
}

// ExtractStatusFromError 把提取错误映射为文件元数据 extract_status。
func ExtractStatusFromError(err error) string {
	switch {
	case err == nil:
		return ExtractStatusOK
	case errors.Is(err, ErrDocFilenameOnly), errors.Is(err, ErrDocNoText):
		return ExtractStatusFilenameOnly
	case errors.Is(err, ErrDocEncrypted):
		return ExtractStatusEncrypted
	default:
		return ExtractStatusParseFailed
	}
}

// OCRFunc 单张图片的文字识别函数；nil 表示当前环境无 OCR 能力。
// 实现方负责引擎选择（本地优先 / 云端兜底）与超时，实现在 embed/vector 侧注入。
type OCRFunc func(imagePath string) (string, error)
