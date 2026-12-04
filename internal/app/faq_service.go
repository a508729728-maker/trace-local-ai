package app

import (
	"embed"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:embed all:faqdata
var faqDataFS embed.FS

// FAQDoc 一篇 FAQ 文档的元信息。
// Path 为相对 faqdata 根目录的路径，用于 GetFAQContent 读取内容。
type FAQDoc struct {
	ID   string `json:"id"`   // 文档标识（文件名去 .md 后缀）
	Name string `json:"name"` // 文档显示名（文件名去 .md 后缀）
	Path string `json:"path"` // 内容读取路径（相对 faqdata）
}

// FAQCategory FAQ 分类，对应 faqdata 下的一个子目录。
type FAQCategory struct {
	ID   string   `json:"id"`   // 分类标识（目录名）
	Name string   `json:"name"` // 分类显示名（去掉序号前缀）
	Docs []FAQDoc `json:"docs"` // 分类下文档列表
}

// FAQService 桌面端 FAQ 帮助文档服务。
// 文档以 md 源文件形式通过 go:embed 内嵌到主程序，前端获取原始 md 文本后自行解析渲染，
// 避免在 Vue 源码中硬编码帮助文档，便于集中维护。
type FAQService struct{}

// NewFAQService 创建 FAQ 服务
func NewFAQService() *FAQService {
	return &FAQService{}
}

// ListFAQCategories 返回全部 FAQ 分类及文档列表（按目录序号排序）。
func (s *FAQService) ListFAQCategories() []FAQCategory {
	entries, err := fs.ReadDir(faqDataFS, "faqdata")
	if err != nil {
		return nil
	}
	var cats []FAQCategory
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cat := FAQCategory{
			ID:   e.Name(),
			Name: cleanCategoryName(e.Name()),
			Docs: s.listDocs("faqdata/" + e.Name()),
		}
		if len(cat.Docs) == 0 {
			continue
		}
		cats = append(cats, cat)
	}
	sort.Slice(cats, func(i, j int) bool {
		return cats[i].ID < cats[j].ID
	})
	return cats
}

// GetFAQContent 返回指定 FAQ 文档的原始 md 文本（path 为 ListFAQCategories 中的 Doc.Path）。
func (s *FAQService) GetFAQContent(faqPath string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(faqPath), "/")
	// 仅允许读取 faqdata 内的 md 文件，防止路径穿越
	if clean == "" || strings.Contains(clean, "..") || !strings.HasSuffix(clean, ".md") {
		return ""
	}
	data, err := faqDataFS.ReadFile(path.Join("faqdata", clean))
	if err != nil {
		return ""
	}
	return string(data)
}

// listDocs 扫描分类目录下的 md 文档
func (s *FAQService) listDocs(dir string) []FAQDoc {
	entries, err := fs.ReadDir(faqDataFS, dir)
	if err != nil {
		return nil
	}
	var docs []FAQDoc
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		docs = append(docs, FAQDoc{
			ID:   id,
			Name: id,
			Path: strings.TrimPrefix(path.Join(dir, e.Name()), "faqdata/"),
		})
	}
	sort.Slice(docs, func(i, j int) bool {
		return docs[i].ID < docs[j].ID
	})
	return docs
}

// cleanCategoryName 去掉目录名前的数字序号前缀，如 "01-安装与启动" -> "安装与启动"
func cleanCategoryName(dirName string) string {
	name := dirName
	if i := strings.IndexByte(name, '-'); i >= 0 {
		prefix := name[:i]
		isDigit := true
		for _, r := range prefix {
			if r < '0' || r > '9' {
				isDigit = false
				break
			}
		}
		if isDigit {
			name = name[i+1:]
		}
	}
	return strings.TrimSpace(name)
}
