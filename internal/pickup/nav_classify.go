package pickup

import (
	"fmt"
	"net/url"
	"strings"
)

// ==================== 网址导航导入分类（任务3） ====================
// 两种模式：
//   folder —— 书签原生文件夹：Netscape 解析出的叶子文件夹名直接作为分类名
//   domain —— 域名关键词智能归类：内置域名规则表匹配，未命中归入"未分类"

const (
	NavClassifyFolder = "folder"
	NavClassifyDomain = "domain"
)

// navDomainRules 内置域名规则表：域名后缀 → 分类名（按声明顺序匹配，先命中先用）
var navDomainRules = []struct {
	Domains  []string
	Category string
}{
	{[]string{"github.com", "gitee.com", "gitlab.com", "bitbucket.org"}, "代码托管"},
	{[]string{"stackoverflow.com", "segmentfault.com", "juejin.cn", "csdn.net", "cnblogs.com", "oschina.net", "v2ex.com"}, "技术社区"},
	{[]string{"google.com", "bing.com", "baidu.com", "duckduckgo.com", "sogou.com", "so.com"}, "搜索引擎"},
	{[]string{"npmjs.com", "pypi.org", "pkg.go.dev", "maven.org", "nuget.org", "rubygems.org"}, "包管理"},
	{[]string{"chatgpt.com", "claude.ai", "deepseek.com", "kimi.moonshot.cn", "doubao.com", "qwen.ai", "yuanbao.tencent.com"}, "AI 工具"},
	{[]string{"bilibili.com", "youtube.com", "iqiyi.com", "youku.com", "v.qq.com", "douyin.com"}, "视频"},
	{[]string{"taobao.com", "jd.com", "tmall.com", "pinduoduo.com", "amazon.com", "suning.com"}, "购物"},
	{[]string{"weibo.com", "xiaohongshu.com", "zhihu.com", "tieba.baidu.com", "douban.com"}, "社交"},
	{[]string{"163.com", "126.com", "qq.com", "gmail.com", "outlook.com", "foxmail.com"}, "邮箱"},
	{[]string{"alibabacloud.com", "aliyun.com", "cloud.tencent.com", "huaweicloud.com", "aws.amazon.com", "azure.com"}, "云服务"},
	{[]string{"cnki.net", "wanfangdata.com.cn", "arxiv.org", "scholar.google.com"}, "学术"},
	{[]string{"12306.cn", "ctrip.com", "qunar.com", "tuniu.com", "meituan.com", "dianping.com"}, "出行生活"},
}

// navDomainCategory 按域名规则返回目标分类名，未命中返回空串
func navDomainCategory(rawURL string) string {
	host := navURLHost(rawURL)
	if host == "" {
		return ""
	}
	for _, rule := range navDomainRules {
		for _, d := range rule.Domains {
			if host == d || strings.HasSuffix(host, "."+d) {
				return rule.Category
			}
		}
	}
	return ""
}

// navURLHost 提取 URL 主机名（剥 www. 前缀，转小写）
func navURLHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	return host
}

// NavClassifyTarget 计算单个书签条目的目标分类名
func NavClassifyTarget(folderName, rawURL, mode string) string {
	if mode == NavClassifyDomain {
		if cat := navDomainCategory(rawURL); cat != "" {
			return cat
		}
		return uncategorizedFolderName
	}
	// folder 模式（默认）：原生叶子文件夹名，空则归"未分类"
	if name := strings.TrimSpace(folderName); name != "" {
		return name
	}
	return uncategorizedFolderName
}

// ApplyNavImport 将 Netscape 解析结果导入导航库（按 mode 分类），返回实际新增站点数。
// 同 URL 跨文件夹重复时仅保留一条（UpsertSite 同 URL 更新），计数以前后差值为准。
// ai 模式需走 ApplyNavImportWithTarget 注入 AI 分类结果；此处误传时按域名规则兜底。
func ApplyNavImport(store *NavStore, folders []NetscapeFolder, mode string) (int, error) {
	if mode == NavClassifyAI {
		mode = NavClassifyDomain // 无 AI 结果时兜底，保证导入可用
	}
	return ApplyNavImportWithTarget(store, folders, func(folderName, rawURL string) string {
		return NavClassifyTarget(folderName, rawURL, mode)
	})
}

// ApplyNavImportWithTarget 按调用方提供的目标分类函数导入（AI 模式入口）
func ApplyNavImportWithTarget(store *NavStore, folders []NetscapeFolder, target func(folderName, rawURL string) string) (int, error) {
	if store == nil {
		return 0, fmt.Errorf("导航库未初始化")
	}
	if target == nil {
		return 0, fmt.Errorf("分类函数为空")
	}
	before, err := store.CountSites()
	if err != nil {
		return 0, err
	}

	// 批量导入合并落盘：避免每条书签都重写整份 cache.json
	store.BeginBulk()
	defer store.EndBulk()

	for _, f := range folders {
		for _, it := range f.Items {
			catName := target(f.Name, it.URL)
			catID, err := store.EnsureCategory(catName)
			if err != nil {
				return 0, fmt.Errorf("创建分类 %q: %w", catName, err)
			}
			if _, err := store.UpsertSite(catID, it.Title, it.URL, "", it.Icon); err != nil {
				return 0, fmt.Errorf("导入站点 %s: %w", it.URL, err)
			}
		}
	}

	after, err := store.CountSites()
	if err != nil {
		return 0, err
	}
	return after - before, nil
}
