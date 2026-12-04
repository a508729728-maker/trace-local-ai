package pickup

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
)

// TestDecodeTextFileEncodings 导入时的编码识别：UTF-8 / UTF-8 BOM / GBK / UTF-16LE BOM 都要还原成正确文本
func TestDecodeTextFileEncodings(t *testing.T) {
	want := "# 中文标题\r\n\r\n正文内容，含标点符号。\r\n"
	if got := DecodeTextFile([]byte(want)); got != want {
		t.Fatalf("UTF-8 原文被改动: %q", got)
	}

	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(want))
	if err != nil {
		t.Fatalf("构造 GBK 样本失败: %v", err)
	}
	if got := DecodeTextFile(gbk); got != want {
		t.Fatalf("GBK 未正确解码: %q", got)
	}

	bomUTF8 := append([]byte{0xEF, 0xBB, 0xBF}, []byte(want)...)
	if got := DecodeTextFile(bomUTF8); got != want {
		t.Fatalf("UTF-8 BOM 未剥离: %q", got)
	}

	utf16le, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(want))
	if err != nil {
		t.Fatalf("构造 UTF-16 样本失败: %v", err)
	}
	if got := DecodeTextFile(utf16le); got != want {
		t.Fatalf("UTF-16LE 未正确解码: %q", got)
	}
}

// TestDecodeTextFileMoreEncodings 覆盖 Big5 / Shift_JIS / 无 BOM UTF-16：这些是"导入后仍乱码"的常见来源
func TestDecodeTextFileMoreEncodings(t *testing.T) {
	cases := []struct {
		name string
		want string
		enc  encoding.Encoding
	}{
		{"Big5", "繁體中文測試，這是一段文字。\r\n", traditionalchinese.Big5},
		{"Shift_JIS", "日本語のテストです。文字化けしないでください。\r\n", japanese.ShiftJIS},
	}
	for _, c := range cases {
		data, err := c.enc.NewEncoder().Bytes([]byte(c.want))
		if err != nil {
			t.Fatalf("%s 样本构造失败: %v", c.name, err)
		}
		got, enc, confident := DecodeTextFileEx(data)
		if got != c.want {
			t.Fatalf("%s 未正确解码（识别为 %s）: %q", c.name, enc, got)
		}
		if !confident {
			t.Fatalf("%s 应判定为可信，got %s", c.name, enc)
		}
	}

	// 无 BOM 的 UTF-16LE（记事本另存偶尔会丢 BOM）
	want := "# 中文标题\r\n\r\n正文内容，含标点符号。\r\n"
	bom, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(want))
	if err != nil {
		t.Fatalf("构造 UTF-16 样本失败: %v", err)
	}
	got, enc, confident := DecodeTextFileEx(bom[2:])
	if got != want || enc != EncUTF16LE || !confident {
		t.Fatalf("无 BOM UTF-16LE 识别失败: enc=%s confident=%v got=%q", enc, confident, got)
	}
}

// TestDemojibakeText 混编码正文（GBK 里粘进 UTF-8 段落）可就地逆转，且正常文字不受影响
func TestDemojibakeText(t *testing.T) {
	normal := "张衡突然感觉，身体里多了些东西，一些明悟，大脑好像开窍了。"
	gbkTail := "青狼，身高一米，长约两米"
	utf8Part := "性能指标（启动速度、内存上限、最大支持文件数量、检索延迟）、兼容性、异常场景。"
	// 模拟真实成因：UTF-8 段落被当成 GBK 解码
	mojibake, err := simplifiedchinese.GBK.NewDecoder().Bytes([]byte(utf8Part))
	if err != nil {
		t.Fatalf("构造乱码样本失败: %v", err)
	}
	src := normal + "\n" + gbkTail + string(mojibake) + "\n* 需求里写清楚「不做什么」。"

	out, n := DemojibakeText(src)
	if n == 0 {
		t.Fatalf("未识别出可逆转片段: %q", out)
	}
	// 已被替换成 U+FFFD 的坏字节无法还原（那部分字符会缺），但主体必须恢复可读
	if !strings.Contains(out, "性能指标（启动速度、内存上限") || !strings.Contains(out, "兼容性") {
		t.Fatalf("乱码片段未还原: %q", out)
	}
	if !strings.Contains(out, normal) || !strings.Contains(out, gbkTail) {
		t.Fatalf("正常文字被改动: %q", out)
	}
	if before, after := strings.Count(src, "\uFFFD"), strings.Count(out, "\uFFFD"); after > before {
		t.Fatalf("逆转不应新增替换字符: %d -> %d", before, after)
	}
	// 纯正常文本不应被改动
	if same, n2 := DemojibakeText(normal + "\n" + gbkTail); n2 != 0 || same != normal+"\n"+gbkTail {
		t.Fatalf("正常文本被误改（%d 处）: %q", n2, same)
	}
}

// TestNotesSaveBlocksGarbledContent 正文乱码（大量 U+FFFD）不得覆盖库内正常正文——
// 这是早期"打开就乱码、越存越坏"的根因防线
func TestNotesSaveBlocksGarbledContent(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	n, err := st.Create("正常笔记", "这是一段完全正常的中文正文。", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	garbled := strings.Repeat("锟斤拷\uFFFD", 500)
	if err := st.Save(n.ID, "正常笔记", garbled, ""); err == nil {
		t.Fatalf("乱码正文应被拒绝写入")
	}
	got, _ := st.Get(n.ID)
	if got.Content != "这是一段完全正常的中文正文。" {
		t.Fatalf("原文被覆盖: %q", got.Content)
	}
}

// TestNotesRepairImportEncoding 导入原文件存档 + 软件内重新转码：
// 用户不需要回到原始文件重新导入，换一种编码即可把乱码正文修回来
func TestNotesRepairImportEncoding(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	want := "# 中文标题\r\n\r\n这是一段 GBK 编码的正文，导入时不应该乱码。\r\n"
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(want))
	if err != nil {
		t.Fatalf("构造 GBK 样本失败: %v", err)
	}
	// 模拟早期版本：正文已是乱码
	n, err := st.Create("乱码笔记", strings.Repeat("\uFFFD", 60), "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := st.ArchiveImport(n.ID, gbk, "novel.txt", EncGB18030, true); err != nil {
		t.Fatalf("ArchiveImport: %v", err)
	}

	info, err := st.ImportInfo(n.ID)
	if err != nil || !info.HasOriginal || info.Bad == 0 {
		t.Fatalf("存档信息不符: %+v err=%v", info, err)
	}

	pv, err := st.PreviewImportDecode(n.ID, EncGB18030)
	if err != nil || !strings.Contains(pv.Preview, "中文标题") || pv.Bad != 0 {
		t.Fatalf("预览不符: %+v err=%v", pv, err)
	}

	res, err := st.RepairImportEncoding(n.ID, EncGB18030)
	if err != nil {
		t.Fatalf("RepairImportEncoding: %v", err)
	}
	if res["new_bad"].(int) != 0 {
		t.Fatalf("修复后仍有乱码: %+v", res)
	}
	got, _ := st.Get(n.ID)
	if !strings.Contains(got.Content, "GBK 编码的正文") {
		t.Fatalf("正文未修复: %q", got.Content)
	}
	if strings.Contains(got.Title, "\uFFFD") {
		t.Fatalf("标题未修复: %q", got.Title)
	}
	mirror, err := os.ReadFile(filepath.Join(st.DataDir(), "md", n.ID+".md"))
	if err != nil || !strings.Contains(string(mirror), "GBK 编码的正文") {
		t.Fatalf("Markdown 镜像未同步: %v %q", err, string(mirror))
	}

	// 彻底删除笔记时，导入存档一并清理
	if err := st.DeleteForever(n.ID); err != nil {
		t.Fatalf("DeleteForever: %v", err)
	}
	if _, err := os.Stat(filepath.Join(st.DataDir(), "imports", n.ID+".orig")); !os.IsNotExist(err) {
		t.Fatalf("导入存档应随笔记删除: %v", err)
	}
}

// TestNotesCRUD 覆盖笔记增删改查 / 搜索 / 标签 / 待办 / 归档 / 回收站 / Markdown 镜像
func TestNotesCRUD(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	// 新建：正文含 Markdown 复选框，标签为中文
	n, err := st.Create("购物清单", "- [ ] 牛奶\n- [x] 面包", "生活")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if n.Title != "购物清单" || n.Tags != "生活" {
		t.Fatalf("创建结果不符: %+v", n)
	}
	// Markdown 明文镜像必须落盘
	mirror := filepath.Join(st.DataDir(), "md", n.ID+".md")
	if _, err := os.Stat(mirror); err != nil {
		t.Fatalf("Markdown 镜像缺失: %v", err)
	}

	// 查询：命中正文关键词 / 标签过滤
	if items, _ := st.List("牛奶", "", "all"); len(items) != 1 {
		t.Fatalf("关键词搜索失败, got %d", len(items))
	}
	if items, _ := st.List("", "生活", "all"); len(items) != 1 {
		t.Fatalf("标签过滤失败, got %d", len(items))
	}
	if items, _ := st.List("不存在的内容", "", "all"); len(items) != 0 {
		t.Fatalf("无匹配应为 0, got %d", len(items))
	}

	// 标签汇总
	tags, err := st.Tags()
	if err != nil || len(tags) != 1 || tags[0] != "生活" {
		t.Fatalf("标签汇总失败: %v %v", tags, err)
	}

	// 待办聚合：1 项未完成 / 2 项全部
	if todos, _ := st.TodoList(false); len(todos) != 1 {
		t.Fatalf("未完成待办应为 1, got %d", len(todos))
	}
	if todos, _ := st.TodoList(true); len(todos) != 2 {
		t.Fatalf("全部待办应为 2, got %d", len(todos))
	}

	// 勾选回写：翻转第 0 行后应无未完成项
	if err := st.TodoToggle(n.ID, 0); err != nil {
		t.Fatalf("TodoToggle: %v", err)
	}
	if todos, _ := st.TodoList(false); len(todos) != 0 {
		t.Fatalf("勾选后未完成待办应为 0, got %d", len(todos))
	}
	got, _ := st.Get(n.ID)
	if !strings.Contains(got.Content, "- [x] 牛奶") {
		t.Fatalf("勾选未回写正文: %q", got.Content)
	}

	// 保存：标题/正文/标签同时更新，标签归一化去重
	if err := st.Save(n.ID, "购物清单（改）", "- [ ] 鸡蛋", "生活，采购,生活"); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, _ = st.Get(n.ID)
	if got.Title != "购物清单（改）" || got.Tags != "生活,采购" {
		t.Fatalf("保存结果不符: %+v", got)
	}
	data, _ := os.ReadFile(mirror)
	if !strings.Contains(string(data), "鸡蛋") {
		t.Fatalf("镜像未同步: %q", string(data))
	}

	// 归档：默认列表不可见，归档列表可见
	_ = st.SetArchived(n.ID, true)
	if items, _ := st.List("", "", "all"); len(items) != 0 {
		t.Fatalf("归档后默认列表应为 0, got %d", len(items))
	}
	if items, _ := st.List("", "", "archived"); len(items) != 1 {
		t.Fatalf("归档列表应为 1, got %d", len(items))
	}
	_ = st.SetArchived(n.ID, false)

	// 回收站：软删除 → 恢复 → 彻底删除（镜像一并清理）
	_ = st.SetTrashed(n.ID, true)
	if items, _ := st.List("", "", "trash"); len(items) != 1 {
		t.Fatalf("回收站应为 1, got %d", len(items))
	}
	_ = st.SetTrashed(n.ID, false)
	if items, _ := st.List("", "", "all"); len(items) != 1 {
		t.Fatalf("恢复后应为 1, got %d", len(items))
	}
	if err := st.DeleteForever(n.ID); err != nil {
		t.Fatalf("DeleteForever: %v", err)
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("彻底删除后镜像应消失: %v", err)
	}
}

// TestNotesListMetaOmitsContent 列表元数据不携带正文（大笔记不再把整篇正文经 IPC 推给前端），
// 但搜索 / 摘要仍基于正文，导出用的 List 也仍返回完整正文。
func TestNotesListMetaOmitsContent(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	body := strings.Repeat("长文正文内容。\n", 50000) // ~450KB，模拟导入的大文件
	if _, err := st.Create("大文件笔记", body, ""); err != nil {
		t.Fatalf("Create: %v", err)
	}

	metas, err := st.ListMeta("", "", "all")
	if err != nil || len(metas) != 1 {
		t.Fatalf("ListMeta: %v len=%d", err, len(metas))
	}
	if metas[0].Content != "" {
		t.Fatalf("ListMeta 不应返回正文, got %d 字符", len([]rune(metas[0].Content)))
	}
	if metas[0].Size != len([]rune(body)) || metas[0].Excerpt == "" {
		t.Fatalf("ListMeta 摘要/字数缺失: %+v", metas[0])
	}

	if hits, _ := st.ListMeta("长文正文", "", "all"); len(hits) != 1 {
		t.Fatalf("ListMeta 关键词搜索应命中正文, got %d", len(hits))
	}
	full, _ := st.List("", "", "all")
	if len(full) != 1 || full[0].Content != body {
		t.Fatalf("List 应保留完整正文（导出/AI 依赖）")
	}
}

// TestNotesSyncFromDisk 验证外部丢入 md 目录的 Markdown 会被自动导入
func TestNotesSyncFromDisk(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenNotes(dir)
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	orphan := filepath.Join(st.DataDir(), "md", "orphan-1.md")
	if err := os.WriteFile(orphan, []byte("# 外部笔记\n\n来自文件系统的内容"), 0644); err != nil {
		t.Fatalf("写入外部 md: %v", err)
	}
	st.Close()

	st2, err := OpenNotes(dir)
	if err != nil {
		t.Fatalf("重开 OpenNotes: %v", err)
	}
	defer st2.Close()
	items, err := st2.List("文件系统", "", "all")
	if err != nil || len(items) != 1 {
		t.Fatalf("外部 md 未导入: %v %d", err, len(items))
	}
	if items[0].Title != "外部笔记" {
		t.Fatalf("标题推导失败: %q", items[0].Title)
	}
}

// TestNotesMedia 覆盖媒体保存 / 引用 / 孤立清理
func TestNotesMedia(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	// 保存媒体：返回相对引用，扩展名归一化为小写，文件落盘 media/
	ref, err := st.SaveMedia("My Photo.PNG", []byte("hello-image"))
	if err != nil {
		t.Fatalf("SaveMedia: %v", err)
	}
	if !strings.HasPrefix(ref, "media/") || !strings.HasSuffix(ref, ".png") {
		t.Fatalf("媒体引用不符: %q", ref)
	}
	file := filepath.Join(st.MediaDir(), strings.TrimPrefix(ref, "media/"))
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("媒体未落盘: %v", err)
	}

	// 从磁盘导入媒体
	src := filepath.Join(t.TempDir(), "clip.mp4")
	_ = os.WriteFile(src, []byte("video-bytes"), 0644)
	ref2, err := st.ImportMediaFile(src)
	if err != nil || !strings.HasSuffix(ref2, ".mp4") {
		t.Fatalf("ImportMediaFile: %v %q", err, ref2)
	}

	// 被正文引用时，GC 不删除
	n, _ := st.Create("带图笔记", "看图\n\n![]("+ref+")", "")
	if removed := st.GCMedia(); removed != 0 {
		t.Fatalf("被引用媒体不应被清理, removed=%d", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("被引用媒体被误删: %v", err)
	}

	// 彻底删除笔记后（回拨 mtime 越过保护期），孤立媒体应被清理
	_ = st.DeleteForever(n.ID)
	old := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(file, old, old)
	_ = os.Chtimes(filepath.Join(st.MediaDir(), strings.TrimPrefix(ref2, "media/")), old, old)
	if removed := st.GCMedia(); removed != 2 {
		t.Fatalf("应清理 2 个孤立媒体, got %d", removed)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("孤立媒体未清理: %v", err)
	}
}

// TestNotesMediaHandler 验证 /media/ 静态服务：只放行单层安全文件名，其余一律 404
func TestNotesMediaHandler(t *testing.T) {
	dir := t.TempDir()
	rt := &Runtime{PluginID: "notes", PluginsDir: dir}
	rt.PluginDir = filepath.Join(dir, "notes")

	st := rt.Notes()
	if st == nil {
		t.Fatal("Notes store 未初始化")
	}
	defer st.Close()

	ref, err := st.SaveMedia("pic.png", []byte("PNG-BYTES"))
	if err != nil {
		t.Fatalf("SaveMedia: %v", err)
	}
	h := NotesMediaHandler(rt)

	// 正向：命中已存在的媒体文件
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+ref, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "PNG-BYTES" {
		t.Fatalf("媒体服务异常: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 反向：非 media 路径 / 空名 / 路径穿越 / 非 GET 一律 404
	for _, p := range []string{
		"/index.html",
		"/media/",
		"/media/..%2fnotes.db",
		"/media/" + "%2e%2e",
		`/media/..\notes.db`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("非法路径应 404: %s got %d", p, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+ref, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("非 GET 应 404, got %d", rec.Code)
	}
}

// TestNotesStatsAndEmptyTrash 验证统计与清空回收站
func TestNotesStatsAndEmptyTrash(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	a, _ := st.Create("A", "- [ ] 甲", "")
	b, _ := st.Create("B", "", "")
	_ = st.SetArchived(b.ID, true)
	_ = st.SetTrashed(a.ID, true)

	s, err := st.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if s["total"].(int) != 0 || s["archived"].(int) != 1 || s["trashed"].(int) != 1 {
		t.Fatalf("统计不符: %+v", s)
	}
	if err := st.EmptyTrash(); err != nil {
		t.Fatalf("EmptyTrash: %v", err)
	}
	if items, _ := st.List("", "", "trash"); len(items) != 0 {
		t.Fatalf("清空后回收站应为 0, got %d", len(items))
	}
	if _, err := os.Stat(filepath.Join(st.DataDir(), "md", a.ID+".md")); !os.IsNotExist(err) {
		t.Fatalf("清空回收站后镜像应消失: %v", err)
	}
}

// TestNotesLazyPage 超大笔记懒加载：元数据不带正文、分页拼接与原文一致、越界页夹到最后页
func TestNotesLazyPage(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	line := strings.Repeat("中", 499) + "\n"
	content := strings.Repeat(line, 100) // 约 5 万字符，至少 2 页
	n, err := st.Create("长文", content, "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	meta, err := st.GetMeta(n.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Content != "" || meta.Size != len([]rune(content)) {
		t.Fatalf("元数据不应带正文: size=%d content=%d", meta.Size, len(meta.Content))
	}

	var joined strings.Builder
	count := 0
	for i := 0; ; i++ {
		p, err := st.Page(n.ID, i)
		if err != nil {
			t.Fatalf("Page(%d): %v", i, err)
		}
		if i == 0 {
			count = p.Count
			if p.Chars != meta.Size {
				t.Fatalf("全文字符数不一致: %d != %d", p.Chars, meta.Size)
			}
		}
		if p.Index != i {
			t.Fatalf("页码不符: want %d got %d", i, p.Index)
		}
		joined.WriteString(p.Text)
		if i == count-1 {
			break
		}
	}
	if count < 2 {
		t.Fatalf("5 万字符应切成多页, got %d", count)
	}
	if joined.String() != content {
		t.Fatalf("分页拼接与原文不一致: %d != %d 字符", len([]rune(joined.String())), len([]rune(content)))
	}

	last, err := st.Page(n.ID, 9999)
	if err != nil || last.Index != count-1 {
		t.Fatalf("越界页码应夹到最后页: %+v err=%v", last, err)
	}

	// 懒加载态保存标题只能改元数据，不能碰正文
	if err := st.SaveMeta(n.ID, "改标题", "标签"); err != nil {
		t.Fatalf("SaveMeta: %v", err)
	}
	got, err := st.Get(n.ID)
	if err != nil || got.Content != content || got.Title != "改标题" {
		t.Fatalf("SaveMeta 不应改动正文: title=%q contentLen=%d err=%v", got.Title, len([]rune(got.Content)), err)
	}
}

// TestNotesImportTitle 导入标题：优先用文件名；文件名不像标题时跳过 ==== 等纯符号行
func TestNotesImportTitle(t *testing.T) {
	body := "========================================\n更多精校小说尽在下载站\n超脑黑客 作者：疯狂小强\n"
	if got := importTitle(body, "《超脑黑客》（校对版全本）.txt"); got != "《超脑黑客》（校对版全本）" {
		t.Fatalf("应优先用文件名: %q", got)
	}
	if got := importTitle(body, "123.txt"); got != "更多精校小说尽在下载站" {
		t.Fatalf("文件名无文字时应退回正文首个有意义的行: %q", got)
	}
	if got := deriveTitle("====\n----\n# 第一章 开始\n", ""); got != "第一章 开始" {
		t.Fatalf("应跳过分隔线并去掉 #: %q", got)
	}
}

// TestNotesOutline 超大笔记目录：章节行能被扫出来，页码指向的正文包含该章节标题
func TestNotesOutline(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	var b strings.Builder
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&b, "第%d章 标题%d\n", i, i)
		b.WriteString(strings.Repeat("正文内容。", 5000))
		b.WriteString("\n")
	}
	content := b.String()
	n, err := st.Create("目录测试", content, "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	items, err := st.Outline(n.ID)
	if err != nil {
		t.Fatalf("Outline: %v", err)
	}
	if len(items) != 8 {
		t.Fatalf("应扫出 8 个章节, got %d", len(items))
	}
	for _, it := range items {
		p, err := st.Page(n.ID, it.Page)
		if err != nil {
			t.Fatalf("Page(%d): %v", it.Page, err)
		}
		if !strings.Contains(p.Text, it.Title) {
			t.Fatalf("章节 %q 的页码 %d 未指向该章节", it.Title, it.Page)
		}
	}
}

// TestNotesBackupImport 超大文件导入前备份原文件：字节原样留档，可读回
func TestNotesBackupImport(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNotes: %v", err)
	}
	defer st.Close()

	data := []byte(strings.Repeat("备份内容", 1000))
	p, err := st.BackupImport("小说.txt", data)
	if err != nil {
		t.Fatalf("BackupImport: %v", err)
	}
	back, err := os.ReadFile(p)
	if err != nil || string(back) != string(data) {
		t.Fatalf("备份内容不一致: %v", err)
	}
	if !strings.Contains(p, "backups") || !strings.HasSuffix(p, ".txt") {
		t.Fatalf("备份路径不符: %s", p)
	}
}
