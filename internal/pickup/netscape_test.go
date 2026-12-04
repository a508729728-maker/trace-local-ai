package pickup

import (
	"strings"
	"testing"
)

// TestParseNetscape_Standard 标准结构：书签栏(文件夹)含直达站点与子文件夹（嵌套取叶子名）
func TestParseNetscape_Standard(t *testing.T) {
	htmlContent := `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">
<TITLE>Bookmarks</TITLE>
<H1>Bookmarks</H1>
<DL><p>
    <DT><H3 ADD_DATE="1700000000" PERSONAL_TOOLBAR_FOLDER="true">书签栏</H3>
    <DL><p>
        <DT><A HREF="https://github.com/" ADD_DATE="1700000001" ICON="data:image/png;base64,AAAA">GitHub</A>
        <DT><H3>开发工具</H3>
        <DL><p>
            <DT><A HREF="https://go.dev/" ADD_DATE="1700000002">Go</A>
        </DL><p>
    </DL><p>
</DL><p>`
	folders, err := ParseNetscapeBookmarks([]byte(htmlContent))
	if err != nil {
		t.Fatalf("ParseNetscapeBookmarks() error = %v", err)
	}

	if len(folders) != 2 {
		t.Fatalf("folders len = %d, want 2 (书签栏 + 开发工具), got %+v", len(folders), folders)
	}
	// 书签栏：1 个直达站点
	toolbar := folders[0]
	if toolbar.Name != "书签栏" || len(toolbar.Items) != 1 {
		t.Fatalf("folder[0] = %+v, want 书签栏 with 1 item", toolbar)
	}
	if toolbar.Items[0].Title != "GitHub" || toolbar.Items[0].URL != "https://github.com/" {
		t.Errorf("item[0] = %+v", toolbar.Items[0])
	}
	if toolbar.Items[0].Icon != "data:image/png;base64,AAAA" {
		t.Errorf("ICON attr not extracted: %q", toolbar.Items[0].Icon)
	}
	// 嵌套文件夹取叶子名
	sub := folders[1]
	if sub.Name != "开发工具" || len(sub.Items) != 1 || sub.Items[0].URL != "https://go.dev/" {
		t.Fatalf("folder[1] = %+v, want 开发工具 with Go item", sub)
	}
}

// TestParseNetscape_TopLevelUncategorized 顶层无文件夹书签归「未分类」
func TestParseNetscape_TopLevelUncategorized(t *testing.T) {
	htmlContent := `<DL><p>
	<DT><A HREF="https://example.com/">Example</A>
</DL><p>`
	folders, err := ParseNetscapeBookmarks([]byte(htmlContent))
	if err != nil {
		t.Fatalf("ParseNetscapeBookmarks() error = %v", err)
	}
	if len(folders) != 1 || folders[0].Name != uncategorizedFolderName {
		t.Fatalf("folders = %+v, want 1 uncategorized folder", folders)
	}
	if len(folders[0].Items) != 1 || folders[0].Items[0].URL != "https://example.com/" {
		t.Fatalf("items = %+v", folders[0].Items)
	}
}

// TestParseNetscape_MergeSameNameFolders 同名文件夹（不同层级）条目合并
func TestParseNetscape_MergeSameNameFolders(t *testing.T) {
	htmlContent := `<DL><p>
	<DT><H3>工具</H3><DL><p><DT><A HREF="https://a.com/">A</A></DL><p>
	<DT><H3>其他</H3><DL><p>
		<DT><H3>工具</H3><DL><p><DT><A HREF="https://b.com/">B</A></DL><p>
	</DL><p>
</DL><p>`
	folders, err := ParseNetscapeBookmarks([]byte(htmlContent))
	if err != nil {
		t.Fatalf("ParseNetscapeBookmarks() error = %v", err)
	}
	// 「工具」合并为一个分类（A + B），「其他」为空文件夹
	var tools *NetscapeFolder
	emptyCount := 0
	for i := range folders {
		if folders[i].Name == "工具" {
			tools = &folders[i]
		} else if len(folders[i].Items) == 0 {
			emptyCount++
		}
	}
	if tools == nil || len(tools.Items) != 2 {
		t.Fatalf("工具 folder items = %+v, want merged 2 items", folders)
	}
	if emptyCount != 1 {
		t.Errorf("empty folder count = %d, want 1 (其他)", emptyCount)
	}
}

// TestParseNetscape_SkipAnchorWithoutHref 无 href 的 A（占位锚点）跳过
func TestParseNetscape_SkipAnchorWithoutHref(t *testing.T) {
	htmlContent := `<DL><p>
	<DT><A>占位</A>
	<DT><A HREF="https://ok.com/">OK</A>
</DL><p>`
	folders, err := ParseNetscapeBookmarks([]byte(htmlContent))
	if err != nil {
		t.Fatalf("ParseNetscapeBookmarks() error = %v", err)
	}
	if len(folders) != 1 || len(folders[0].Items) != 1 {
		t.Fatalf("folders = %+v, want 1 item only", folders)
	}
}

// TestParseNetscape_MalformedNotPanic 畸形嵌套不 panic、尽力解析
func TestParseNetscape_MalformedNotPanic(t *testing.T) {
	cases := []string{
		"",                                 // 空
		"<html><body>not bookmarks</body>", // 无 DL
		"<DL><p><DT><H3>孤儿文件夹</H3></DL><p>", // H3 无伴随 DL
		"<DL><DT><A HREF=\">broken",         // 属性畸形
		"<DL><p><DT><H3>A</H3><DL><p><DT><H3>B</H3><DL><p><DT><A HREF=\"https://deep.com/\">D</A></DL>",
	}
	for i, c := range cases {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("case %d panicked: %v", i, r)
				}
			}()
			folders, err := ParseNetscapeBookmarks([]byte(c))
			if err != nil && !strings.Contains(err.Error(), "为空") {
				t.Logf("case %d err = %v (acceptable)", i, err)
			}
			_ = folders
		}()
	}
}
