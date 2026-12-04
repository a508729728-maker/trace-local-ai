package service

// ai_read_chapter_test.go 章节定位读取链路单测（2026-11-07 修复回归 + v2 增强）。
// 覆盖：中文/全角/阿拉伯数字解析、章节目录、单章提取边界、超长行误判过滤、GBK 兜底解码、超长截断；
// v2 新增：大纲锚定（TOC 目录页 LastIndex）、滑动窗口分段与重叠、窗口/DOCX 大纲模式 e2e。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
	"github.com/a508729728-maker/trace-local-ai/internal/extract/extracttest"
)

func TestCnNumToInt(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"10", 10, true},
		{"１０", 10, true},      // 全角
		{"十", 10, true},       // "十" 开头按 1 处理
		{"二十", 20, true},      //
		{"一百零三", 103, true},   //
		{"第10章", 10, false},   // 带外壳不是纯数字串，解析失败（由 parseChapterQuery 拆壳）
		{"", 0, false},        //
		{"abc", 0, false},     //
		{"一万零一", 10001, true}, //
	}
	for _, c := range cases {
		got, ok := cnNumToInt(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("cnNumToInt(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParseChapterQuery(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"list", -1, true},
		{"LIST", -1, true},
		{"目录", -1, true},
		{"章节目录", -1, true},
		{"10", 10, true},
		{" 10 ", 10, true},
		{"第10章", 10, true},
		{"第十二章", 12, true},
		{"２１", 21, true},
		{"", 0, false},
		{"abc", 0, false},
	}
	for _, c := range cases {
		got, ok := parseChapterQuery(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseChapterQuery(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// sampleBook 标准测试书：3 章 + 一段以「第3章」开头的超长正文行（应被误判过滤）。
func sampleBook() string {
	longLine := "第3章内容主要讲了主角在这一阶段经历了种种磨难与成长，" + strings.Repeat("剧情持续推进，", 30) + "最终走向高潮。"
	return "第1章 她醒了\n这是第一章的正文。\n" +
		longLine + "\n" +
		"第2章 长街夜雨\n这是第二章的正文。\n" +
		"第10章 终局\n这是第十章的正文。\n"
}

func TestScanChapterMarks(t *testing.T) {
	marks := scanChapterMarks(sampleBook())
	if len(marks) != 3 {
		t.Fatalf("scanChapterMarks 应识别 3 章（超长正文行不算标题），实际 %d：%+v", len(marks), marks)
	}
	for i, want := range []int{1, 2, 10} {
		if marks[i].num != want {
			t.Errorf("marks[%d].num = %d, want %d", i, marks[i].num, want)
		}
	}
}

func TestScanChapterMarksChapterEnglish(t *testing.T) {
	text := "Chapter 1 Begin\nalpha\nChapter 2 End\nbeta\n"
	marks := scanChapterMarks(text)
	if len(marks) != 2 || marks[0].num != 1 || marks[1].num != 2 {
		t.Fatalf("Chapter N 标题识别失败：%+v", marks)
	}
}

func TestExtractChapterText(t *testing.T) {
	body, total, found := extractChapterText(sampleBook(), 2)
	if !found {
		t.Fatal("第 2 章应被找到")
	}
	if total != 3 {
		t.Errorf("total = %d, want 3", total)
	}
	if !strings.HasPrefix(body, "第2章 长街夜雨") {
		t.Errorf("章正文应以标题行开头，实际：%q", headRunes(body, 20))
	}
	if !strings.Contains(body, "这是第二章的正文") {
		t.Errorf("章正文缺失实际内容：%q", headRunes(body, 50))
	}
	if strings.Contains(body, "第10章") {
		t.Errorf("章正文不应跨到下一章：%q", headRunes(body, 80))
	}

	// 最后一章以全文结尾
	body10, _, found10 := extractChapterText(sampleBook(), 10)
	if !found10 || !strings.Contains(body10, "这是第十章的正文") {
		t.Errorf("最后一章提取失败：found=%v body=%q", found10, headRunes(body10, 50))
	}

	// 越界章号
	if _, _, found99 := extractChapterText(sampleBook(), 99); found99 {
		t.Error("不存在的章号不应命中")
	}
}

func TestListChapterHeadings(t *testing.T) {
	list := listChapterHeadings(sampleBook(), 300)
	if !strings.Contains(list, "1. 第1章 她醒了") {
		t.Errorf("目录缺少第 1 章：%q", list)
	}
	if !strings.Contains(list, "10. 第10章 终局") {
		t.Errorf("目录缺少第 10 章：%q", list)
	}
	if strings.Contains(list, "第3章内容") {
		t.Errorf("目录不应包含超长正文行误判：%q", list)
	}
	// 截断
	list2 := listChapterHeadings(sampleBook(), 2)
	if !strings.Contains(list2, "已截断") {
		t.Errorf("超过上限未注明截断：%q", list2)
	}
	if strings.Contains(list2, "第10章") {
		t.Errorf("截断后不应包含第 10 章：%q", list2)
	}
}

func TestReadFullTextForChapterGBK(t *testing.T) {
	dir := t.TempDir()

	// UTF-8 文件
	p1 := filepath.Join(dir, "utf8.txt")
	if err := os.WriteFile(p1, []byte(sampleBook()), 0644); err != nil {
		t.Fatal(err)
	}
	info1, err := os.Stat(p1)
	if err != nil {
		t.Fatal(err)
	}
	text, err := readFullTextForChapter(p1, info1)
	if err != nil || !strings.Contains(text, "长街夜雨") {
		t.Errorf("UTF-8 读取失败：err=%v text=%q", err, headRunes(text, 50))
	}

	// GBK 文件（老小说常见编码）
	p2 := filepath.Join(dir, "gbk.txt")
	gbkData, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("第1章 她醒了\n这是第一章的正文。\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, gbkData, 0644); err != nil {
		t.Fatal(err)
	}
	info2, err := os.Stat(p2)
	if err != nil {
		t.Fatal(err)
	}
	text2, err := readFullTextForChapter(p2, info2)
	if err != nil || !strings.Contains(text2, "长街夜雨") && !strings.Contains(text2, "她醒了") {
		t.Errorf("GBK 解码失败：err=%v text=%q", err, headRunes(text2, 50))
	}
	_, _, found := extractChapterText(text2, 1)
	if !found {
		t.Error("GBK 解码后应能定位第 1 章")
	}
}

func TestReadDocumentWithChapterModes(t *testing.T) {
	s := &AIService{}
	dir := t.TempDir()
	p := filepath.Join(dir, "book.txt")
	if err := os.WriteFile(p, []byte(sampleBook()), 0644); err != nil {
		t.Fatal(err)
	}

	// list 模式
	out := s.readDocumentWithChapter(context.Background(), p, "list", nil)
	if !strings.Contains(out, "章节目录") || !strings.Contains(out, "第1章 她醒了") {
		t.Errorf("list 模式输出异常：%q", headRunes(out, 120))
	}

	// 章号模式
	out = s.readDocumentWithChapter(context.Background(), p, "第2章", nil)
	if !strings.Contains(out, "第 2 章全文") || !strings.Contains(out, "长街夜雨") {
		t.Errorf("章号模式输出异常：%q", headRunes(out, 120))
	}

	// 越界章号
	out = s.readDocumentWithChapter(context.Background(), p, "99", nil)
	if !strings.Contains(out, "未找到第 99 章") || !strings.Contains(out, "共 3 章") {
		t.Errorf("越界章号提示异常：%q", headRunes(out, 120))
	}

	// 非法参数
	out = s.readDocumentWithChapter(context.Background(), p, "abc", nil)
	if !strings.Contains(out, "无法从") {
		t.Errorf("非法章节参数提示异常：%q", headRunes(out, 120))
	}

	// 无章节结构文档
	p2 := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(p2, []byte("这是一段没有章节结构的普通文档内容。"), 0644); err != nil {
		t.Fatal(err)
	}
	out = s.readDocumentWithChapter(context.Background(), p2, "list", nil)
	if !strings.Contains(out, "未识别到") {
		t.Errorf("无章节结构提示异常：%q", headRunes(out, 120))
	}

	// 无章节参数 → 开头摘录（短文档直接返回全文，不附引导文案）
	out = s.readDocumentWithChapter(context.Background(), p, "", nil)
	if !strings.Contains(out, "[来源1]") || !strings.Contains(out, "她醒了") {
		t.Errorf("无章节参数摘录异常：%q", headRunes(out, 160))
	}

	// 长文档无章节参数 → 附 chapter 引导文案
	longBook := sampleBook() + strings.Repeat("正文内容持续堆叠。", 400)
	p3 := filepath.Join(dir, "long.txt")
	if err := os.WriteFile(p3, []byte(longBook), 0644); err != nil {
		t.Fatal(err)
	}
	out = s.readDocumentWithChapter(context.Background(), p3, "", nil)
	if !strings.Contains(out, "chapter=\"list\"") || !strings.Contains(out, "已截断") {
		t.Errorf("长文档摘录未附章节引导：%q", tailRunes(out, 160))
	}
}

func TestReadDocumentWithChapterTruncation(t *testing.T) {
	s := &AIService{}
	dir := t.TempDir()
	// 第 1 章正文超过 chapterBodyMaxRunes（12000 字）
	huge := "第1章 巨章\n" + strings.Repeat("内容", 7000) + "\n第2章 末章\n结尾。"
	p := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(p, []byte(huge), 0644); err != nil {
		t.Fatal(err)
	}
	out := s.readDocumentWithChapter(context.Background(), p, "1", nil)
	if !strings.Contains(out, "已截断") {
		t.Errorf("超长章未截断：%d chars", len([]rune(out)))
	}
	if strings.Count(out, "内容")*2 > chapterBodyMaxRunes+200 {
		t.Errorf("截断后正文超上限：%d runes", len([]rune(out)))
	}
}

// headRunes 取字符串前 n 个 rune（测试输出截断用，避免超长失败信息）。
func headRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// tailRunes 取字符串后 n 个 rune（检查输出尾部提示用）。
func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}

// ━━━━━━━━━━ v2：目录特征提取（outline）与滑动窗口（window） ━━━━━━━━━━

// TestOutlineToMarks 大纲条目锚定回正文：TOC 目录页先于正文出现时 LastIndex 应锚到正文，
// 正文未出现的标题跳过，超短标题跳过；同名标题去重且锚点单调递增。
func TestOutlineToMarks(t *testing.T) {
	// TOC 目录页在前、正文在后
	text := "目录\n第一章 总览……1\n第二章 设计……9\n\n第一章 总览\n这是正文内容。\n第二章 设计\n更多正文。"
	entries := []extract.OutlineEntry{
		{Level: 1, Title: "第一章 总览"},
		{Level: 1, Title: "第二章 设计"},
	}
	marks := outlineToMarks(text, entries)
	if len(marks) != 2 {
		t.Fatalf("marks = %d 项，want 2", len(marks))
	}
	wantStarts := []int{
		strings.LastIndex(text, "第一章 总览"),
		strings.LastIndex(text, "第二章 设计"),
	}
	for i, w := range wantStarts {
		if marks[i].start != w {
			t.Errorf("marks[%d].start = %d, want 正文锚点 %d（而非目录页）", i, marks[i].start, w)
		}
		if marks[i].num != i+1 {
			t.Errorf("marks[%d].num = %d, want %d", i, marks[i].num, i+1)
		}
	}
	if marks[0].level != 1 || marks[1].level != 1 {
		t.Errorf("层级透传失败：%v", []int{marks[0].level, marks[1].level})
	}

	// 正文未出现的标题跳过；单字标题跳过
	marks = outlineToMarks("正文里只有这个词。", []extract.OutlineEntry{
		{Level: 1, Title: "不存在的标题"},
		{Level: 1, Title: "词"},
	})
	if len(marks) != 0 {
		t.Errorf("未出现/超短标题应全部跳过，got %v", marks)
	}

	// 同名标题×3：全部收敛到最后一次出现，不产生重复锚点
	marks = outlineToMarks("概要\nA 部分\n概要\nB 部分\n概要\nC 部分", []extract.OutlineEntry{
		{Level: 1, Title: "概要"}, {Level: 1, Title: "概要"}, {Level: 1, Title: "概要"},
	})
	seen := map[int]bool{}
	for _, m := range marks {
		if seen[m.start] {
			t.Errorf("同名标题锚点重复：%d", m.start)
		}
		seen[m.start] = true
	}
	if len(marks) != 1 {
		t.Errorf("同名标题应去重为 1 个锚点，got %d", len(marks))
	}
}

// TestWindowIndex 滑动窗口分段：6000 字窗口 + 800 字重叠 + rune 边界安全；短文档不启用。
func TestWindowIndex(t *testing.T) {
	// 短文档边界：恰好 9000 字不启用
	if _, ok := windowIndex(strings.Repeat("字", chapterWindowMinRunes)); ok {
		t.Error("9000 字边界不应启用窗口模式")
	}

	text := strings.Repeat("甲", 5200) + strings.Repeat("乙", 9800) // 15000 字
	wins, ok := windowIndex(text)
	if !ok {
		t.Fatal("15000 字应启用窗口模式")
	}
	if len(wins) != 3 {
		t.Fatalf("窗口数 = %d, want 3（6000+800 重叠推进）", len(wins))
	}
	if wins[0].start != 0 || wins[0].startRunes != 0 {
		t.Errorf("win1 起点异常：%d/%d", wins[0].start, wins[0].startRunes)
	}
	if wins[1].startRunes != 5200 {
		t.Errorf("win2 startRunes = %d, want 5200（步长 6000-800）", wins[1].startRunes)
	}
	// 重叠校验：win2 起点在 win1 终点之前（重叠 800 字）
	if wins[1].start >= wins[0].end {
		t.Error("相邻窗口无重叠")
	}
	// rune 边界安全：切出的窗口文本必须完整可解码
	for _, w := range wins {
		span := text[w.start:w.end]
		if !utf8.ValidString(span) {
			t.Errorf("win%d 切片破坏 rune 边界", w.num)
		}
	}
	// 末窗覆盖到文末
	if wins[2].end != len(text) {
		t.Errorf("win3.end = %d, want %d（覆盖到文末）", wins[2].end, len(text))
	}
}

// TestReadDocumentWithChapterWindowE2E 无结构长文 txt → 窗口地图 + 按窗口号读取（上下文重叠不断裂）。
func TestReadDocumentWithChapterWindowE2E(t *testing.T) {
	s := &AIService{}
	dir := t.TempDir()
	marker := "窗口二的独特标记内容"
	body := strings.Repeat("甲", 5200) + marker + strings.Repeat("乙", 15000-5200-len([]rune(marker)))
	p := filepath.Join(dir, "plain_long.txt")
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	// list → 窗口地图
	out := s.readDocumentWithChapter(context.Background(), p, "list", nil)
	if !strings.Contains(out, "1. 窗口（第 1-6000 字）") || !strings.Contains(out, "2. 窗口（第 5201-11200 字）") {
		t.Errorf("窗口地图异常：%q", headRunes(out, 200))
	}
	if !strings.Contains(out, "chapter 参数传窗口号") {
		t.Errorf("窗口地图未附导航提示：%q", tailRunes(out, 120))
	}

	// 窗口号读取：win2 覆盖 rune 5200..11200，标记在其中
	out = s.readDocumentWithChapter(context.Background(), p, "2", nil)
	if !strings.Contains(out, "窗口 2 全文") || !strings.Contains(out, marker) {
		t.Errorf("窗口 2 读取异常：%q", headRunes(out, 160))
	}

	// 越界窗口号
	out = s.readDocumentWithChapter(context.Background(), p, "99", nil)
	if !strings.Contains(out, "未找到窗口 99") || !strings.Contains(out, "共 3 个窗口") {
		t.Errorf("越界窗口提示异常：%q", headRunes(out, 160))
	}
}

// TestReadDocumentWithChapterDocxOutline DOCX 大纲模式 e2e：Heading 样式识别 + 锚定正文 + 条目号读取。
func TestReadDocumentWithChapterDocxOutline(t *testing.T) {
	s := &AIService{}
	dir := t.TempDir()
	p := extracttest.WriteZip(t, filepath.Join(dir, "design.docx"), map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>项目背景</w:t></w:r></w:p>
    <w:p><w:r><w:t>项目源于内部效能瓶颈。</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>方案设计</w:t></w:r></w:p>
    <w:p><w:r><w:t>方案设计采用三层递进结构。</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>落地计划</w:t></w:r></w:p>
    <w:p><w:r><w:t>分两个里程碑推进。</w:t></w:r></w:p>
  </w:body>
</w:document>`,
	})

	// list → 大纲目录
	out := s.readDocumentWithChapter(context.Background(), p, "list", nil)
	if !strings.Contains(out, "章节目录") || !strings.Contains(out, "1. 项目背景") || !strings.Contains(out, "3. 落地计划") {
		t.Errorf("大纲目录异常：%q", headRunes(out, 200))
	}

	// 条目号读取 → 大纲条目 2 全文（正文锚点起、下一锚点止）
	out = s.readDocumentWithChapter(context.Background(), p, "2", nil)
	if !strings.Contains(out, "大纲条目 2全文") || !strings.Contains(out, "三层递进结构") {
		t.Errorf("大纲条目读取异常：%q", headRunes(out, 160))
	}
	if strings.Contains(out, "项目源于内部效能瓶颈") {
		t.Errorf("条目 2 不应包含条目 1 的正文：%q", headRunes(out, 160))
	}

	// 越界条目号
	out = s.readDocumentWithChapter(context.Background(), p, "9", nil)
	if !strings.Contains(out, "未找到大纲条目 9") || !strings.Contains(out, "大纲共 3 项") {
		t.Errorf("越界条目提示异常：%q", headRunes(out, 160))
	}
}
