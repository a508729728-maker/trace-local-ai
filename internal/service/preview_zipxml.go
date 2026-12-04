package service

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// maxZipExtractSize ZIP 内单条目解压上限（防解压炸弹）
const maxZipExtractSize = 30 * 1024 * 1024

// errZipEntryNotFound 表示 ZIP 中不存在指定条目
var errZipEntryNotFound = errors.New("zip entry not found")

// readZipEntry 读取 ZIP 中指定名称的条目内容（限制解压大小）
func readZipEntry(zipPath, name string) ([]byte, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	for _, f := range r.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, maxZipExtractSize+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxZipExtractSize {
			return nil, fmt.Errorf("条目 %s 解压后超过 %s", name, formatSize(maxZipExtractSize))
		}
		return data, nil
	}
	return nil, fmt.Errorf("%w: %s", errZipEntryNotFound, name)
}

// zipEntryPrefixSuffix 返回 ZIP 中匹配前缀+后缀的条目名（按名称中的数字自然排序，保证 slide1 < slide2 < slide10）
func zipEntryPrefixSuffix(zipPath, prefix, suffix string) ([]string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	var names []string
	for _, f := range r.File {
		if strings.HasPrefix(f.Name, prefix) && strings.HasSuffix(f.Name, suffix) {
			names = append(names, f.Name)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		return entryNum(names[i], len(prefix)) < entryNum(names[j], len(prefix))
	})
	return names, nil
}

// entryNum 提取文件名中前缀后的数字部分
func entryNum(name string, prefixLen int) int {
	s := name[prefixLen:]
	if end := strings.IndexByte(s, '.'); end >= 0 {
		s = s[:end]
	}
	n, _ := strconv.Atoi(s)
	return n
}

// collectXMLTexts 流式收集 XML 中指定 Local 名元素的全部文本
// 使用 encoding/xml 正确处理命名空间、实体转义与自闭合标签（替代手写前缀匹配）
// 返回文本列表；maxItems>0 时限制条数，truncated 表示是否因超限提前终止
func collectXMLTexts(data []byte, local string, maxItems int) (texts []string, truncated bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	for {
		tok, err := dec.Token()
		if err != nil {
			return texts, truncated
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != local {
			continue
		}

		// 收集该元素文本，直到与之配对的 EndElement（token 流良构嵌套，depth==0 即配对结束）
		var sb strings.Builder
		depth := 0
	collect:
		for {
			it, err := dec.Token()
			if err != nil {
				return texts, truncated
			}
			switch v := it.(type) {
			case xml.StartElement:
				depth++
			case xml.CharData:
				sb.Write(v)
			case xml.EndElement:
				if depth == 0 {
					if text := strings.TrimSpace(sb.String()); text != "" {
						texts = append(texts, text)
						if maxItems > 0 && len(texts) >= maxItems {
							return texts, true
						}
					}
					break collect
				}
				depth--
			}
		}
	}
}

// parseSharedStrings 解析 xlsx sharedStrings.xml（<si> 内多个 <t> 富文本 run 拼接为一条）
func parseSharedStrings(data []byte) []string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var result []string
	var inSI bool
	var cur strings.Builder

	for {
		tok, err := dec.Token()
		if err != nil {
			return result
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if v.Name.Local == "si" {
				inSI = true
				cur.Reset()
			}
		case xml.CharData:
			if inSI {
				cur.Write(v)
			}
		case xml.EndElement:
			if v.Name.Local == "si" {
				if s := strings.TrimSpace(cur.String()); s != "" {
					result = append(result, s)
				}
				inSI = false
			}
		}
	}
}

// parseSheetCells 解析 xlsx 工作表单元格文本
// 正确处理共享字符串索引（t="s"）、内联字符串（t="inlineStr"）、公式结果（t="str"）与数字单元格
// 返回拼接文本；maxCells>0 时限制条数，truncated 表示是否因超限提前终止
func parseSheetCells(data []byte, shared []string, maxCells int) (string, bool) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false

	var sb strings.Builder
	var cellType string
	var vText, tText strings.Builder
	var inV, inT bool
	count := 0

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "c":
				cellType = ""
				vText.Reset()
				tText.Reset()
				for _, a := range v.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
			case "v":
				inV = true
			case "t":
				// 仅内联字符串场景收集 <t>，避免误收样式等无关文本
				inT = cellType == "inlineStr"
			}
		case xml.CharData:
			if inV {
				vText.Write(v)
			} else if inT {
				tText.Write(v)
			}
		case xml.EndElement:
			switch v.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				var cell string
				switch cellType {
				case "s": // 共享字符串索引
					if idx, e := strconv.Atoi(strings.TrimSpace(vText.String())); e == nil && idx >= 0 && idx < len(shared) {
						cell = shared[idx]
					}
				case "inlineStr":
					cell = tText.String()
				default: // 数字/公式结果/布尔等直接取 <v> 原文
					cell = vText.String()
				}
				if cell = strings.TrimSpace(cell); cell != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(cell)
					count++
					if maxCells > 0 && count >= maxCells {
						return sb.String(), true
					}
				}
			}
		}
	}
	return sb.String(), false
}
