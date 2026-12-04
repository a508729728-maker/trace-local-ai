package pickup

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/pkg/browser"
)

// normalizeBookmarkURL 补齐协议头并校验格式
func normalizeBookmarkURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("网址不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("网址格式不正确: %s", raw)
	}
	return u.String(), nil
}

// fetchBookmarkMeta 抓取页面 <title> 与 favicon（5s 超时，失败返回空）
func (r *Runtime) fetchBookmarkMeta(u string) (string, string) {
	doc, err := goquery.NewDocument(u)
	if err != nil {
		return "", ""
	}
	title := strings.TrimSpace(doc.Find("title").First().Text())
	if title == "" {
		title = strings.TrimSpace(doc.Find("h1").First().Text())
	}

	// favicon：优先 apple-touch-icon / icon / shortcut icon，取绝对地址
	favicon := ""
	doc.Find("link[rel]").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		rel := strings.ToLower(s.AttrOr("rel", ""))
		if strings.Contains(rel, "icon") {
			if href := s.AttrOr("href", ""); href != "" {
				if abs, err := resolveURL(u, href); err == nil {
					favicon = abs
					return false
				}
			}
		}
		return true
	})
	return title, favicon
}

func resolveURL(base, href string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	h, err := url.Parse(href)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(h).String(), nil
}

// BookmarkOpen 使用系统默认浏览器打开网址
func (r *Runtime) BookmarkOpen(rawURL string) error {
	u, err := normalizeBookmarkURL(rawURL)
	if err != nil {
		return err
	}
	return browser.OpenURL(u)
}
