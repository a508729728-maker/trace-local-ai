package skills

import (
	"archive/zip"
	"context"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
)

const (
	// maxOOXMLPartBytes 单个 XML 部件读取上限，防超大工作表/文档撑爆内存。
	maxOOXMLPartBytes = 16 << 20
	// maxOOXMLTotalBytes 单次容错扫描读取总量上限。
	maxOOXMLTotalBytes = 64 << 20
)

var (
	// ooxmlTextEntryRe 允许参与正文扫描的 OOXML 部件（正文/页眉页脚/共享字符串/工作表/幻灯片）。
	ooxmlTextEntryRe = regexp.MustCompile(`(?i)^(` +
		`word/document\.xml|word/header\d+\.xml|word/footer\d+\.xml|` +
		`word/footnotes\.xml|word/endnotes\.xml|` +
		`xl/sharedStrings\.xml|xl/worksheets/sheet\d+\.xml|` +
		`ppt/slides/slide\d+\.xml|ppt/notesSlides/notesSlide\d+\.xml)`)
	// 三种常见文本节点：Word / DrawingML(PPT) / Spreadsheet 共享字符串。
	ooxmlTextRes = []*regexp.Regexp{
		regexp.MustCompile(`(?s)<w:t[^>]*>(.*?)</w:t>`),
		regexp.MustCompile(`(?s)<a:t[^>]*>(.*?)</a:t>`),
		regexp.MustCompile(`(?s)<t[^>]*>(.*?)</t>`),
	}
)

// OfficeReadSkill 纯本地办公文档读取技能：PDF / Docx / Xlsx / Pptx 文本提取。
// 明确禁止调用任何大模型或网络接口。
//
// 两级策略：
//  1. 复用 extract 统一提取层（带体积闸与解析预算）；
//  2. 统一提取层判为「无正文」时，直接扫描 OOXML 容器内的文本部件（容错兜底）。
type OfficeReadSkill struct{}

// Name 实现 Skill 接口。
func (s *OfficeReadSkill) Name() string { return NameOfficeRead }

// Execute 实现 Skill 接口：input 为本地文件绝对路径。
func (s *OfficeReadSkill) Execute(ctx context.Context, input string) (string, error) {
	path := strings.TrimSpace(input)
	if path == "" {
		return "", fmt.Errorf("文件路径为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法访问文件: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("是目录，不是可读文档")
	}

	// 策略一：统一提取层（纯本地解析）。
	if text, err := extract.ExtractDocumentText(path); err == nil && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text), nil
	}

	// 策略二：OOXML 容器容错扫描（标准解析器失败时的兜底）。
	if text, err := scanOOXMLText(ctx, path); err == nil && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text), nil
	}

	return "", extract.ErrDocNoText
}

// scanOOXMLText 直接扫描 docx/xlsx/pptx 压缩包内的文本部件。
// 不依赖完整 OOXML 结构校验，仅提取文本节点，用于抢救结构异常但仍含文字的文档。
func scanOOXMLText(ctx context.Context, path string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()

	var parts []string
	var total int64
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if !ooxmlTextEntryRe.MatchString(f.Name) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxOOXMLPartBytes))
		rc.Close()
		if err != nil || len(data) == 0 {
			continue
		}
		total += int64(len(data))
		if total > maxOOXMLTotalBytes {
			break
		}
		for _, re := range ooxmlTextRes {
			for _, m := range re.FindAllSubmatch(data, -1) {
				txt := strings.TrimSpace(html.UnescapeString(string(m[1])))
				if txt != "" {
					parts = append(parts, txt)
				}
			}
		}
	}
	if len(parts) == 0 {
		return "", extract.ErrDocNoText
	}
	return strings.Join(parts, "\n"), nil
}
