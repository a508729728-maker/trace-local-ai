package data

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newMaintenanceFixture 构造 <root>/data/app.db + <root>/plugins 的测试环境。
func newMaintenanceFixture(t *testing.T) (*Service, *Maintenance, string) {
	t.Helper()
	appRoot := t.TempDir()
	dataDir := filepath.Join(appRoot, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	dbPath := filepath.Join(dataDir, "app.db")
	repo, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	svc := NewService(repo, nil)
	m := NewMaintenance(svc, dbPath, appRoot, nil)
	t.Cleanup(func() { _ = repo.Close() })
	return svc, m, appRoot
}

func pushNote(t *testing.T, svc *Service, id, title string, rev int64) {
	t.Helper()
	at := time.Now().Add(time.Duration(rev) * time.Minute)
	rec := Record{
		LocalID:   id,
		Op:        OpUpsert,
		Title:     title,
		Body:      "摘要",
		Content:   "正文 " + title,
		Meta:      json.RawMessage(`{}`),
		Rev:       rev,
		CreatedAt: at.Format(time.RFC3339Nano),
		UpdatedAt: at.Format(time.RFC3339Nano),
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "k-" + id, Records: []Record{rec}}, []string{"notes:rw"}); err != nil {
		t.Fatalf("push %s: %v", id, err)
	}
}

// TestAuditReportsProjectionDrift 业务行与搜索投影不一致时，体检要给出缺失/多余。
func TestAuditReportsProjectionDrift(t *testing.T) {
	svc, m, _ := newMaintenanceFixture(t)
	pushNote(t, svc, "n1", "第一条", 1)
	pushNote(t, svc, "n2", "第二条", 1)

	// 人为删掉一条投影，模拟旧索引搬迁残留
	if _, err := svc.repo.db.Exec(`DELETE FROM plugin_items_fts WHERE local_id = 'n1'`); err != nil {
		t.Fatalf("delete fts row: %v", err)
	}
	report, err := m.Audit()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	var health *IndexHealth
	for i := range report.IndexHealth {
		if report.IndexHealth[i].PluginID == "notes" {
			health = &report.IndexHealth[i]
		}
	}
	if health == nil {
		t.Fatalf("missing notes index health: %+v", report.IndexHealth)
	}
	if health.Expected != 2 || health.Indexed != 1 || health.Missing != 1 {
		t.Fatalf("unexpected health: %+v", *health)
	}
	if len(report.Warnings) == 0 {
		t.Fatal("expected a warning for projection drift")
	}

	// 重建后偏差归零
	if _, err := m.RebuildSearchProjection(); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	report, err = m.Audit()
	if err != nil {
		t.Fatalf("audit after rebuild: %v", err)
	}
	for _, h := range report.IndexHealth {
		if h.PluginID == "notes" && (h.Missing != 0 || h.Extra != 0) {
			t.Fatalf("drift remains after rebuild: %+v", h)
		}
	}
}

// TestAuditLegacyNotes 遗留 notes.db 行数多于主库时，体检要报告缺口。
func TestAuditLegacyNotes(t *testing.T) {
	svc, m, appRoot := newMaintenanceFixture(t)
	pushNote(t, svc, "n1", "已入主库", 1)

	notesDir := filepath.Join(appRoot, "plugins", "notes")
	if err := os.MkdirAll(notesDir, 0755); err != nil {
		t.Fatalf("mkdir notes dir: %v", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(notesDir, "notes.db"))
	if err != nil {
		t.Fatalf("open legacy notes db: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE notes (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	for _, id := range []string{"n1", "n2", "n3"} {
		if _, err := db.Exec(`INSERT INTO notes (id, title) VALUES (?, ?)`, id, id); err != nil {
			t.Fatalf("insert legacy row: %v", err)
		}
	}
	db.Close()

	report, err := m.Audit()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	var notes *LegacySource
	for i := range report.Sources {
		if report.Sources[i].PluginID == "notes" {
			notes = &report.Sources[i]
		}
	}
	if notes == nil {
		t.Fatalf("missing notes legacy source: %+v", report.Sources)
	}
	if notes.LegacyRows != 3 || notes.MainRows != 1 || notes.Missing != 2 {
		t.Fatalf("unexpected legacy audit: %+v", *notes)
	}
}

// TestSnapshotAndPendingRestore 快照可生成、可排队，并在下次启动时整体替换 app.db。
func TestSnapshotAndPendingRestore(t *testing.T) {
	svc, m, appRoot := newMaintenanceFixture(t)
	pushNote(t, svc, "n1", "快照前", 1)

	snap, err := m.CreateSnapshot()
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
	if err := validateSnapshot(snap.Path); err != nil {
		t.Fatalf("validate snapshot: %v", err)
	}
	if err := m.ScheduleRestore(snap.Name); err != nil {
		t.Fatalf("schedule restore: %v", err)
	}
	pending, err := m.PendingRestore()
	if err != nil || pending == nil {
		t.Fatalf("pending restore: %+v err=%v", pending, err)
	}

	// 关闭当前连接后模拟启动早期回滚
	if err := svc.Close(); err != nil {
		t.Fatalf("close service: %v", err)
	}
	applied, err := ApplyPendingRestore(filepath.Join(appRoot, "data"), nil)
	if err != nil || !applied {
		t.Fatalf("apply pending restore: applied=%v err=%v", applied, err)
	}
	if _, err := os.Stat(filepath.Join(appRoot, "data", restorePendingName)); !os.IsNotExist(err) {
		t.Fatalf("pending marker should be removed: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(appRoot, "data"))
	if err != nil {
		t.Fatalf("read data dir: %v", err)
	}
	retired := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "app.db.retired-") {
			retired++
		}
	}
	if retired != 1 {
		t.Fatalf("expected one retired app.db, got %d (%v)", retired, entries)
	}

	reopened, err := Open(filepath.Join(appRoot, "data", "app.db"))
	if err != nil {
		t.Fatalf("reopen restored db: %v", err)
	}
	defer reopened.Close()
	var count int64
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM plugin_notes WHERE plugin_id='notes'`).Scan(&count); err != nil {
		t.Fatalf("count restored rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("restored rows = %d, want 1", count)
	}
}
