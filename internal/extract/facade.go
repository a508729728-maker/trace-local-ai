package extract

// ExtractDocumentText 提取文件正文（失败/为空返回哨兵错误）；不需要 OCR 时使用。
func ExtractDocumentText(path string) (string, error) { return extractDocTextFile(path) }

// ExtractDocumentTextWithOCR 同 ExtractDocumentText，额外允许扫描版 PDF 走 OCR（ocr 为 nil 时行为与前者一致）。
func ExtractDocumentTextWithOCR(path string, ocr OCRFunc) (string, error) {
	return extractDocTextFileWithOCR(path, ocr)
}
