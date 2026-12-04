package service

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

const maxMindmapSize = 20 * 1024 * 1024

// mindNode 规范化思维导图节点（前端 MindNode.vue 渲染契约）
type mindNode struct {
	Title    string      `json:"title"`
	Children []*mindNode `json:"children,omitempty"`
}

// init 注册思维导图预览（.xmind / .mm / .opml）
func init() {
	registerSingle(".xmind", "mindmap", "application/x-mindtree", maxMindmapSize, 0, (*PreviewService).previewMindmap)
	registerSingle(".mm", "mindmap", "application/x-mindtree", maxMindmapSize, 0, (*PreviewService).previewMindmap)
	registerSingle(".opml", "mindmap", "application/x-mindtree", maxMindmapSize, 0, (*PreviewService).previewMindmap)
}

// previewMindmap 预览思维导图文件（统一输出 mindNode JSON 树）
func (s *PreviewService) previewMindmap(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	ext := strings.ToLower(filepath.Ext(filePath))

	root, err := parseMindmap(ext, filePath)
	if err != nil {
		s.logger.Warnf("[Preview] 解析思维导图失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("解析思维导图失败: %v", err)
		return data
	}

	b, err := json.Marshal(root)
	if err != nil {
		data.CanPreview = false
		data.Error = fmt.Sprintf("序列化思维导图失败: %v", err)
		return data
	}

	data.CanPreview = true
	data.Content = string(b)
	return data
}

// parseMindmap 按扩展名分发解析
func parseMindmap(ext, filePath string) (*mindNode, error) {
	switch ext {
	case ".xmind":
		return parseXmind(filePath)
	case ".mm":
		return parseFreeMind(filePath)
	case ".opml":
		return parseOPML(filePath)
	}
	return nil, fmt.Errorf("不支持的思维导图格式 %s", ext)
}

// ---------- .xmind ----------

// parseXmind 解析 .xmind（ZIP 容器：新版 content.json / 旧版 XMind 8 content.xml）
func parseXmind(filePath string) (*mindNode, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	for _, f := range r.File {
		switch f.Name {
		case "content.json":
			return readXmindJSON(f)
		case "content.xml":
			return readXmindXML(f)
		}
	}
	return nil, fmt.Errorf("xmind 包中未找到 content.json/content.xml")
}

// readLimited 读取 ZIP 条目内容（限制解压大小）
func readLimited(rc io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(rc, maxZipExtractSize))
}

// xmindSheet / xmindTopic 对应新版 content.json 结构
type xmindSheet struct {
	RootTopic *xmindTopic `json:"rootTopic"`
}

type xmindTopic struct {
	Title    string         `json:"title"`
	Children *xmindChildren `json:"children"`
}

type xmindChildren struct {
	Attached []xmindTopic `json:"attached"`
	Detached []xmindTopic `json:"detached"`
}

// readXmindJSON 解析新版 content.json
func readXmindJSON(f *zip.File) (*mindNode, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := readLimited(rc)
	if err != nil {
		return nil, err
	}

	var sheets []xmindSheet
	if err := json.Unmarshal(data, &sheets); err != nil {
		// 兼容单画布对象格式
		var one xmindSheet
		if err2 := json.Unmarshal(data, &one); err2 != nil {
			return nil, err
		}
		sheets = []xmindSheet{one}
	}
	if len(sheets) == 0 || sheets[0].RootTopic == nil {
		return nil, fmt.Errorf("xmind 内容为空")
	}

	root := xmindToNode(*sheets[0].RootTopic)
	if len(sheets) > 1 {
		root.Children = append(root.Children, &mindNode{
			Title: fmt.Sprintf("（共 %d 个画布，仅显示第 1 个）", len(sheets)),
		})
	}
	return root, nil
}

// xmindToNode 递归转换 xmind 主题树
func xmindToNode(t xmindTopic) *mindNode {
	n := &mindNode{Title: t.Title}
	if t.Children != nil {
		for _, c := range append(t.Children.Attached, t.Children.Detached...) {
			n.Children = append(n.Children, xmindToNode(c))
		}
	}
	return n
}

// readXmindXML 解析旧版 XMind 8 content.xml（topic/title 树）
func readXmindXML(f *zip.File) (*mindNode, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, maxZipExtractSize))
	dec.Strict = false

	var stack []*mindNode
	var root *mindNode
	var inTitle bool
	var cur strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "topic":
				n := &mindNode{}
				if len(stack) > 0 {
					parent := stack[len(stack)-1]
					parent.Children = append(parent.Children, n)
				} else if root == nil {
					root = n
				}
				stack = append(stack, n)
			case "title":
				inTitle = true
				cur.Reset()
			}
		case xml.CharData:
			if inTitle {
				cur.Write(v)
			}
		case xml.EndElement:
			switch v.Name.Local {
			case "title":
				inTitle = false
				if len(stack) > 0 {
					stack[len(stack)-1].Title = strings.TrimSpace(cur.String())
				}
			case "topic":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("xmind 内容为空")
	}
	return root, nil
}

// ---------- .mm / .opml ----------

// parseFreeMind 解析 FreeMind .mm（node TEXT 属性树）
func parseFreeMind(filePath string) (*mindNode, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return parseAttrTree(data, "node", "TEXT")
}

// parseOPML 解析 .opml 大纲（outline text/title 属性树）
func parseOPML(filePath string) (*mindNode, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return parseAttrTreeMultiRoot(data, "outline", "text")
}

// parseAttrTree 解析"同名元素 + 文本属性"型 XML 树（FreeMind）
func parseAttrTree(data []byte, elem, attr string) (*mindNode, error) {
	return parseAttrTreeMultiRoot(data, elem, attr)
}

// parseAttrTreeMultiRoot 同 parseAttrTree，但允许多个顶级元素（顶级节点挂到首节点下）
func parseAttrTreeMultiRoot(data []byte, elem, attr string) (*mindNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var stack []*mindNode
	var root *mindNode

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if v.Name.Local != elem {
				continue
			}
			n := &mindNode{}
			for _, a := range v.Attr {
				if a.Name.Local == attr && n.Title == "" {
					n.Title = strings.TrimSpace(a.Value)
				}
			}
			switch {
			case len(stack) > 0:
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, n)
			case root == nil:
				root = n
			default:
				// 多顶级节点：挂到根节点下
				root.Children = append(root.Children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if v.Name.Local == elem && len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("文件中未找到 %s 节点", elem)
	}
	return root, nil
}
