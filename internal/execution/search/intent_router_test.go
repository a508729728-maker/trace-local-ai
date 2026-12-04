package search

import (
	"strings"
	"testing"
	"time"
)

// intentCase 意图路由表驱动用例
type intentCase struct {
	name    string
	query   string
	want    Intent
	skipSem bool
}

func TestIntentRouter_Classify(t *testing.T) {
	r := NewIntentRouter()

	cases := []intentCase{
		// ===== URL 意图（SkipSemantic=true）=====
		{"https 完整", "https://www.baidu.com/s?wd=周报", IntentURL, true},
		{"http 带路径", "http://taobao.com/p/123", IntentURL, true},
		{"ftp scheme", "ftp://files.example.com/a.zip", IntentURL, true},
		{"大写 scheme", "HTTPS://GitHub.com", IntentURL, true},
		{"www 前缀", "www.github.com/torvalds/linux", IntentURL, true},
		{"大写 WWW", "WWW.BAIDU.COM", IntentURL, true},
		{"裸域名 com", "baidu.com", IntentURL, true},
		{"裸域名 io 带路径", "example.io/docs/guide", IntentURL, true},
		{"裸域名 cn", "example.cn", IntentURL, true},
		{"裸域名带端口", "localhost:8080/health", IntentURL, true},
		{"裸 IPv4", "127.0.0.1:3000", IntentURL, true},
		{"前后空白 trim", "   https://google.com  ", IntentURL, true},

		// ===== 路径意图（SkipSemantic=true）=====
		{"Windows 盘符反斜杠", `D:\工作\2026\周报.docx`, IntentPath, true},
		{"Windows 盘符正斜杠", "C:/Users/PC/Desktop/a.txt", IntentPath, true},
		{"小写盘符", "d:/projects/go", IntentPath, true},
		{"UNC 网络路径", `\\server\share\report.xlsx`, IntentPath, true},
		{"POSIX 绝对路径", "/home/user/docs/a.md", IntentPath, true},
		{"家目录波浪号", "~/Downloads/setup.exe", IntentPath, true},
		{"Windows 家目录反斜杠", `~\Documents`, IntentPath, true},

		// ===== 动作动词意图（SkipSemantic=false，仅打标）=====
		{"打开应用", "打开微信", IntentAction, false},
		{"帮我找+语义宾语", "帮我找上周的周报", IntentAction, false},
		{"删除动作", "删除临时文件", IntentAction, false},
		{"启动动作", "启动记事本", IntentAction, false},
		{"搜索一下", "搜索一下绩效考核表", IntentAction, false},
		{"动作+路径仍判动作（回落融合）", `打开 D:\报告\a.docx`, IntentAction, false},

		// ===== 智能分流意图（SkipSemantic=false，本地先出结果再由前端展开 AI）=====
		{"疑问词长句", "怎么写一份季度工作总结", IntentAI, false},
		{"英文长问句", "how to write a weekly report", IntentAI, false},
		{"英文问号长句", "how to rename a file?", IntentAI, false},
		{"帮我开头长句", "帮我写一份周报", IntentAI, false},
		{"无疑问词仅长句", "帮我规划一下下个月的旅行行程安排", IntentAI, false},
		{"长句含如何", "如何把这个表格里的数据导出成图片", IntentAI, false},
		{"短语含的（自然语言）", "极飞科技的年度报告", IntentAI, false},
		{"短语含的（更长）", "极飞科技2024年的年度财务报告", IntentAI, false},

		// ===== v2.0：硬疑问词零门槛（无论多短，命中即 IntentAI）=====
		{"6字疑问句（原 v1.0 漏判）", "怎么设计架构", IntentAI, false},
		{"两字疑问词", "怎么", IntentAI, false},
		{"两字疑问词：如何", "如何", IntentAI, false},
		{"三字疑问词", "为什么", IntentAI, false},
		{"什么是短句", "什么是周报", IntentAI, false},

		// ===== 短词/关键词仍走本地搜索 =====
		{"短词含的", "我的文档", IntentUnknown, false},
		{"纯关键词", "2024年度报告", IntentUnknown, false},

		// ===== 自然语言问句意图（短问句兜底，SkipSemantic=false，交给 AI 助手）=====
		{"结尾问号", "这个文件在哪？", IntentQuestion, false},
		{"疑问语气", "这份合同还有效吗", IntentQuestion, false},
		{"文件名优先搜索", "怎么使用.docx", IntentUnknown, false},

		// ===== Unknown 回落（SkipSemantic=false，现状两路融合）=====
		{"空查询", "", IntentUnknown, false},
		{"纯空白", "    ", IntentUnknown, false},
		{"普通关键词", "周报", IntentUnknown, false},
		{"文件名带 txt 扩展名", "report.txt", IntentUnknown, false},
		{"版本号带点（末段非字母）", "v1.0", IntentUnknown, false},
		{"下划线文件名点 com（拒域名）", "draft_backup.com", IntentUnknown, false},
		{"中文带点域名（字符集拒绝，宁漏）", "百度.com", IntentUnknown, false},
		{"非白名单 TLD", "archive.xyz123", IntentUnknown, false},
		{"含空格的多词", "绩效考核 表格 模板", IntentUnknown, false},
		{"纯数字", "20261016", IntentUnknown, false},
		{"短词文件名", "合同", IntentUnknown, false},
		// 出处/引文意图：长句也必须先于 AI 长句规则被识别，且强制跳过语义
		{"出处短问句", "这段文字出自哪里", IntentCitation, true},
		{"长段文学描写求出处", "色工程塑料外壳与ThinkPad经典造型的细节评测描写，请问这段原文出自哪篇文章？", IntentCitation, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := r.Classify(c.query)
			if got.Intent != c.want {
				t.Fatalf("Classify(%q) intent=%s, want %s (reason=%s)", c.query, got.Intent, c.want, got.Reason)
			}
			if got.SkipSemantic != c.skipSem {
				t.Fatalf("Classify(%q) SkipSemantic=%v, want %v", c.query, got.SkipSemantic, c.skipSem)
			}
		})
	}
}

// TestIntentRouter_NeverPanic 异常输入不 panic（失败回落铁律）
func TestIntentRouter_NeverPanic(t *testing.T) {
	r := NewIntentRouter()
	// 超长串 / 特殊字符 / 控制字符均须安全回落
	weird := []string{
		strings.Repeat("a", 1_000_000),
		strings.Repeat("/", 10000),
		"\x00\x01\x02\n\t\r",
		"http://\x00\x7f",
		strings.Repeat(`\\`, 50000),
	}
	for i, q := range weird {
		got := r.Classify(q)
		// 唯一硬保证：有返回且不 panic；意图类别不限（超长规则串如何归类不重要）
		_ = got.SkipSemantic
		_ = got.Reason
		_ = i
	}
}

// TestIntentRouter_LatencyUnder1ms 性能铁律：单次判定均值 ≤1ms（纯本地，不允许大模型/IO）。
// 取 1000 次总耗时做断言（避免单次纳秒级计时噪声），均值上限放宽到 100µs（远严于 1ms 目标）。
func TestIntentRouter_LatencyUnder1ms(t *testing.T) {
	r := NewIntentRouter()
	queries := []string{
		"https://www.baidu.com/s?wd=test",
		`D:\工作\2026\周报.docx`,
		"帮我找上周的周报",
		"普通的自然语言搜索关键词内容",
		"www.github.com",
	}
	const n = 1000
	totalStart := time.Now()
	for i := 0; i < n; i++ {
		_ = r.Classify(queries[i%len(queries)])
	}
	total := time.Since(totalStart)
	avgMicros := float64(total.Microseconds()) / float64(n)
	if avgMicros > 100 {
		t.Fatalf("Classify avg=%.1fµs, want ≤100µs (1ms target with 10x margin)", avgMicros)
	}
	t.Logf("Classify avg=%.2fµs over %d mixed queries", avgMicros, n)
}

// TestIntentRouter_ZeroAllocation 纯规则路径不应产生堆逃逸（正则匹配/前缀匹配）。
// 仅记录，不做硬断言（Go 版本差异可能改变逃逸行为，避免脆弱测试）。
func TestIntentRouter_ZeroAllocation(t *testing.T) {
	r := NewIntentRouter()
	allocs := testing.AllocsPerRun(100, func() {
		_ = r.Classify("https://example.com/path")
	})
	t.Logf("Classify allocs/run=%.2f", allocs)
}

// TestStripActionPrefix 动作动词剥离：插件聚合用真实检索词，避免"打开淘宝"搜不到。
func TestStripActionPrefix(t *testing.T) {
	cases := map[string]string{
		"打开淘宝":     "淘宝",
		"帮我找一下 淘宝": "淘宝",
		"搜索一下淘宝":   "淘宝",
		"查一下 周报":   "周报",
		"打开文件夹":    "", // 纯动词短语，调用方保留原查询
		"淘宝":       "淘宝",
		" 打开 淘宝 ":  "淘宝",
		"打开所在文件夹":  "", // 长前缀优先于"打开"
	}
	for input, want := range cases {
		if got := StripActionPrefix(input); got != want {
			t.Errorf("StripActionPrefix(%q) = %q, want %q", input, got, want)
		}
	}
}
