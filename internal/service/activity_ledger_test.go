package service

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// ===== 阶梯四：文件活动台账单测 =====

func TestActivityLedgerRecordCountsAndGroups(t *testing.T) {
	l := NewFileActivityLedger("", nil)
	l.Record("created", `D:\工作\项目A\src\main.go`)
	l.Record("modified", `D:\工作\项目A\src\util.go`)
	l.Record("deleted", `D:\工作\项目B\old.txt`)
	l.Record("renamed", `D:\工作\项目B\a.txt`)

	day := l.Day(time.Now().Format(activityDateLayout))
	if day.Created != 1 || day.Modified != 1 || day.Deleted != 1 || day.Renamed != 1 {
		t.Fatalf("计数不符：%+v", day)
	}
	if day.Total() != 4 {
		t.Fatalf("Total 应为 4，实际 %d", day.Total())
	}
	if day.Dirs[`D:\工作\项目A`] != 2 {
		t.Errorf("目录聚合应把 src 层收敛到前两级：%+v", day.Dirs)
	}
	if day.Exts[".go"] != 2 || day.Exts[".txt"] != 2 {
		t.Errorf("扩展名聚合不符：%+v", day.Exts)
	}
	if !l.HasData() {
		t.Error("HasData 应为 true")
	}
}

func TestActivityLedgerIgnoresUnknownEventAndEmptyPath(t *testing.T) {
	l := NewFileActivityLedger("", nil)
	l.Record("watcher:change", `D:\a\b.txt`) // 非文件事件
	l.Record("created", "")

	if l.HasData() {
		t.Fatalf("未知事件/空路径不应入库：%+v", l.days)
	}
}

func TestActivityLedgerRecentDaysAndDayMissing(t *testing.T) {
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	l := NewFileActivityLedger("", nil)
	l.now = func() time.Time { return base }

	days := l.RecentDays(3)
	want := []string{"2026-03-10", "2026-03-09", "2026-03-08"}
	for i, w := range want {
		if days[i] != w {
			t.Fatalf("RecentDays[%d]=%s，期望 %s", i, days[i], w)
		}
	}
	if got := l.RecentDays(0); got != nil {
		t.Errorf("RecentDays(0) 应为 nil，实际 %v", got)
	}

	// 无记录的日期返回零值结构（Date 已填），而不是 nil
	empty := l.Day("2026-03-01")
	if empty == nil || empty.Date != "2026-03-01" || empty.Total() != 0 {
		t.Fatalf("缺失日期应返回零值结构：%+v", empty)
	}
}

func TestActivityLedgerPrunesBeyondRetention(t *testing.T) {
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.Local)
	l := NewFileActivityLedger("", nil)
	l.now = func() time.Time { return base }
	l.Record("created", `D:\a\b.txt`)
	if len(l.days) != 1 {
		t.Fatalf("应只有 1 天记录：%+v", l.days)
	}

	// 跨过保留期后再记录：旧桶被清理
	l.now = func() time.Time { return base.AddDate(0, 0, activityRetentionDays+1) }
	l.Record("created", `D:\a\c.txt`)

	if _, ok := l.days["2026-03-01"]; ok {
		t.Errorf("超出保留期的日期桶应被清理：%+v", l.days)
	}
	if len(l.days) != 1 {
		t.Errorf("清理后应仅剩当天：%+v", l.days)
	}
}

func TestActivityLedgerFlushAndLoad(t *testing.T) {
	dir := t.TempDir()
	l := NewFileActivityLedger(dir, nil)
	l.Record("created", `D:\工作\a.txt`)
	l.Record("modified", `D:\工作\a.txt`)

	if err := l.Flush(); err != nil {
		t.Fatalf("Flush 失败：%v", err)
	}
	snapshot := filepath.Join(dir, time.Now().Format(activityDateLayout)+".json")
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("快照未落盘：%v", err)
	}
	if _, err := os.Stat(snapshot + ".tmp"); !os.IsNotExist(err) {
		t.Error("原子写的临时文件应已被改名清理")
	}

	// 二次 Flush：无脏数据 → 不重写
	if err := l.Flush(); err != nil {
		t.Fatalf("空 Flush 不应报错：%v", err)
	}

	loaded := NewFileActivityLedger(dir, nil)
	loaded.Load()
	day := loaded.Day(time.Now().Format(activityDateLayout))
	if day.Created != 1 || day.Modified != 1 {
		t.Fatalf("加载后计数不符：%+v", day)
	}
	if day.Dirs[`D:\工作`] != 2 {
		t.Errorf("加载后目录分布不符：%+v", day.Dirs)
	}
}

func TestActivityLedgerLoadSkipsCorruptedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "2026-01-01.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not-a-date.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	l := NewFileActivityLedger(dir, nil)
	l.Load() // 不应 panic
	if l.HasData() {
		t.Error("损坏/非法文件名不应被加载")
	}
}

func TestActivityLedgerCapsDistributions(t *testing.T) {
	l := NewFileActivityLedger("", nil)

	// 触发目录上限（超过 activityMaxDirsPerDay 个不同目录）
	for i := 0; i < activityMaxDirsPerDay+50; i++ {
		l.Record("created", filepath.Join(`D:\`, "d"+strconv.Itoa(i), "f.txt"))
	}
	// 触发扩展名上限
	for i := 0; i < activityMaxExtsPerDay+50; i++ {
		l.Record("created", filepath.Join(`D:\capped`, "f."+strconv.Itoa(i)))
	}

	day := l.Day(time.Now().Format(activityDateLayout))
	if len(day.Dirs) > activityMaxDirsPerDay {
		t.Errorf("目录分布超出上限：%d", len(day.Dirs))
	}
	if len(day.Exts) > activityMaxExtsPerDay {
		t.Errorf("扩展名分布超出上限：%d", len(day.Exts))
	}
}

func TestActivityLedgerNilSafe(t *testing.T) {
	var l *FileActivityLedger
	l.Record("created", `D:\a\b.txt`) // 不应 panic
	if err := l.Flush(); err != nil {
		t.Errorf("nil 台账 Flush 不应报错：%v", err)
	}
	if l.HasData() {
		t.Error("nil 台账 HasData 应为 false")
	}
	if day := l.Day("2026-01-01"); day == nil || day.Date != "2026-01-01" {
		t.Errorf("nil 台账 Day 应返回零值结构：%+v", day)
	}
}

func TestActivityDirKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`D:\工作\项目A\src\main.go`, `D:\工作\项目A`},
		{`D:\工作\a.txt`, `D:\工作`},
		{`D:\a.txt`, `D:\`},
	}
	for _, c := range cases {
		if got := activityDirKey(c.in); got != c.want {
			t.Errorf("activityDirKey(%q)=%q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestTopGroupsOrderAndLimit(t *testing.T) {
	counts := map[string]int{".go": 3, ".txt": 5, ".md": 5, ".png": 1}
	got := topGroups(counts, 3)
	if len(got) != 3 {
		t.Fatalf("应截断到 3 条：%+v", got)
	}
	// 计数降序，同计数按 key 升序（.md 在 .txt 之前）
	if got[0].Key != ".md" || got[0].Count != 5 {
		t.Errorf("首位应为 .md=5（同计数 key 升序）：%+v", got)
	}
	if got[1].Key != ".txt" {
		t.Errorf("第二位应为 .txt：%+v", got)
	}
	if got[2].Key != ".go" {
		t.Errorf("第三位应为 .go：%+v", got)
	}
	if out := topGroups(nil, 3); out != nil {
		t.Errorf("空输入应返回 nil：%+v", out)
	}
}
