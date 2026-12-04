package pickup

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// ==================== Netscape 书签 HTML 解析 ====================
// 兼容 Chrome/Edge/Firefox 导出的 bookmark.html（Netscape Bookmark File 格式）。
// 结构：<DL> 内 <DT><H3>文件夹</H3> 与 <DT><A HREF=..>标题</A>；H3 后伴随同名 DL 为其内容。
// 解析器输出扁平文件夹列表（叶子文件夹名作分类名，嵌套同名合并），导入层再做分类映射。

// NetscapeItem 书签条目（单个网址）
type NetscapeItem struct {
	Title string // <A> 文本（空则回落 URL）
	URL   string // HREF 归一化前原始值
	Icon  string // ICON 属性（data URI 或空）
}

// NetscapeFolder 书签文件夹 → 导航分类
type NetscapeFolder struct {
	Name  string // 文件夹名（嵌套取叶子名）
	Items []NetscapeItem
}

// uncategorizedFolderName 无文件夹书签的默认归属
const uncategorizedFolderName = "未分类"

// ParseNetscapeBookmarks 解析 Netscape 书签 HTML 为文件夹列表。
// 容错：无文件夹包裹的顶层书签归入「未分类」；畸形嵌套不 panic，尽力解析。
func ParseNetscapeBookmarks(htmlContent []byte) ([]NetscapeFolder, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(htmlContent)))
	if err != nil {
		return nil, fmt.Errorf("解析书签 HTML: %w", err)
	}
	if len(doc.Nodes) == 0 {
		return nil, fmt.Errorf("书签 HTML 为空")
	}

	folders := make([]NetscapeFolder, 0, 16)
	stack := make([]string, 0, 8)
	parseChildren(doc.Nodes[0], &stack, &folders)

	// 空文件夹（仅文件夹名无条目）保留还是丢弃？保留——用户书签里的空文件夹是有意义的结构，
	// 导入层建分类后用户可手动补站点。
	return folders, nil
}

// parseChildren 遍历节点兄弟链。parseNode 返回下一个待处理节点：
// 默认为当前节点的 NextSibling；H3 消费伴随 DL 时返回 DL 之后的节点，
// 避免同一 DL 被重复展开（重复展开时栈已 pop，条目会错误落入「未分类」）。
func parseChildren(n *html.Node, stack *[]string, folders *[]NetscapeFolder) {
	for c := n.FirstChild; c != nil; {
		c = parseNode(c, stack, folders)
	}
}

// parseNode 处理单个节点，返回下一个待处理的兄弟节点
func parseNode(n *html.Node, stack *[]string, folders *[]NetscapeFolder) *html.Node {
	if n.Type != html.ElementNode {
		return n.NextSibling
	}
	switch n.Data {
	case "h3":
		// 文件夹：push 名字 → 消费伴随 DL（下一个元素兄弟；部分导出器会把 DL 嵌在 DT 内）→ pop
		name := strings.TrimSpace(nodeText(n))
		if name == "" {
			name = uncategorizedFolderName
		}
		*stack = append(*stack, name)
		ensureFolder(folders, leafName(*stack))

		if sib := nextElementSibling(n); sib != nil && sib.Data == "dl" {
			parseChildren(sib, stack, folders)
			popStack(stack)
			return sib.NextSibling // 伴随 DL 已消费，从其后继续
		} else if dl := firstChildDL(n); dl != nil {
			parseChildren(dl, stack, folders)
			popStack(stack)
			return n.NextSibling
		}
		// 无伴随 DL（空文件夹）：仅注册分类，立即 pop 保持栈平衡
		popStack(stack)
		return n.NextSibling
	case "a":
		item := NetscapeItem{
			Title: strings.TrimSpace(nodeText(n)),
			URL:   strings.TrimSpace(attrValue(n, "href")),
			Icon:  strings.TrimSpace(attrValue(n, "icon")),
		}
		if item.URL != "" {
			addLeafItem(folders, leafName(*stack), item)
		}
		return n.NextSibling
	default:
		// p/dt/dl/其他容器：继续展开（dl 无 H3 前导时内容归属当前栈，栈空 → 未分类）
		parseChildren(n, stack, folders)
		return n.NextSibling
	}
}

func ensureFolder(folders *[]NetscapeFolder, name string) {
	for i := range *folders {
		if (*folders)[i].Name == name {
			return
		}
	}
	*folders = append(*folders, NetscapeFolder{Name: name})
}

func addLeafItem(folders *[]NetscapeFolder, name string, item NetscapeItem) {
	for i := range *folders {
		if (*folders)[i].Name == name {
			(*folders)[i].Items = append((*folders)[i].Items, item)
			return
		}
	}
	*folders = append(*folders, NetscapeFolder{Name: name, Items: []NetscapeItem{item}})
}

// leafName 分类名取文件夹栈叶子（嵌套文件夹如 书签栏>开发 → "开发"；栈空 → 未分类）
func leafName(stack []string) string {
	if len(stack) == 0 {
		return uncategorizedFolderName
	}
	return stack[len(stack)-1]
}

func popStack(stack *[]string) {
	if len(*stack) > 0 {
		*stack = (*stack)[:len(*stack)-1]
	}
}

// firstChildDL 容错：DL 作为 H3 的子节点存在时返回它
func firstChildDL(h3 *html.Node) *html.Node {
	for c := h3.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "dl" {
			return c
		}
	}
	return nil
}

// nextElementSibling 跳过空白文本节点取下一个元素兄弟（多行书签里 H3 与 DL 间有换行）
func nextElementSibling(n *html.Node) *html.Node {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type != html.ElementNode {
			continue
		}
		return s
	}
	return nil
}

// nodeText 收集节点直属文本（不递归子元素——书签 A/H3 的文本都是直属）
func nodeText(n *html.Node) string {
	var sb strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			sb.WriteString(c.Data)
		}
	}
	return sb.String()
}

func attrValue(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}
