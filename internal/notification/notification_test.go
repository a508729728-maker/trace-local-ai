package notification

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ===== 测试替身 =====

type fakeSettings struct{ s model.NotifySettings }

func (f *fakeSettings) GetNotifySettings() model.NotifySettings { return f.s }

type fakeEmitter struct {
	updated int
	toasts  []model.Notification
	strong  []bool
}

func (f *fakeEmitter) Updated() { f.updated++ }

func (f *fakeEmitter) Toast(n model.Notification, strong bool) {
	f.toasts = append(f.toasts, n)
	f.strong = append(f.strong, strong)
}

type fakeNative struct {
	sent       []model.Notification
	foreground bool
}

func (f *fakeNative) Send(n model.Notification) bool {
	f.sent = append(f.sent, n)
	return true
}

func (f *fakeNative) Foreground() bool { return f.foreground }

// ===== 纯函数策略 =====

func TestResolveRules(t *testing.T) {
	ev := Resolve(PushRequest{Source: "system", EventKey: EventIndexFailed, Title: "索引失败"})
	if ev.Priority != PriorityWeak || ev.Lifecycle != LifecycleActionable || ev.Category != CategoryWarning {
		t.Fatalf("index.failed 策略不符: %+v", ev)
	}

	unknown := Resolve(PushRequest{Source: "plugin:foo", EventKey: "foo.bar", Title: "未知"})
	if unknown.Priority != PrioritySilent || unknown.Category != CategoryInfo {
		t.Fatalf("未知事件应降级 P1: %+v", unknown)
	}
	if unknown.Source != "plugin:foo" {
		t.Fatalf("插件来源归一失败: %s", unknown.Source)
	}

	// 插件不允许越过策略表升到 P3
	plugin := Resolve(PushRequest{Source: "plugin:vector", EventKey: EventIndexFailed, Title: "失败", Priority: PriorityStrong})
	if plugin.Priority != PriorityWeak {
		t.Fatalf("插件优先级应被夹紧为 P2: %d", plugin.Priority)
	}
}

func TestWithinQuietHours(t *testing.T) {
	q := model.QuietHoursSettings{Enabled: true, Start: "22:00", End: "08:00"}
	at := func(h, m int) time.Time { return time.Date(2026, 11, 4, h, m, 0, 0, time.Local) }
	if !WithinQuietHours(q, at(23, 0)) || !WithinQuietHours(q, at(7, 59)) {
		t.Fatal("跨夜勿扰判断失败（应为 true）")
	}
	if WithinQuietHours(q, at(12, 0)) || WithinQuietHours(q, at(8, 0)) {
		t.Fatal("跨夜勿扰判断失败（应为 false）")
	}
	if WithinQuietHours(model.QuietHoursSettings{Enabled: false, Start: "22:00", End: "08:00"}, at(23, 0)) {
		t.Fatal("勿扰关闭时不应命中")
	}
}

func TestLimiterMergeAndAllow(t *testing.T) {
	l := NewLimiter()
	now := time.Now()
	if id, ok := l.Merge("k", now, 5*time.Second); ok || id != "" {
		t.Fatal("首次不应命中合并")
	}
	l.Remember("k", "id-1", now)
	if id, ok := l.Merge("k", now.Add(time.Second), 5*time.Second); !ok || id != "id-1" {
		t.Fatal("窗口内应命中合并")
	}
	if _, ok := l.Merge("k", now.Add(10*time.Second), 5*time.Second); ok {
		t.Fatal("窗口外不应命中合并")
	}

	for i := 0; i < bucketCapacity; i++ {
		if !l.Allow("plugin:x", now) {
			t.Fatalf("第 %d 条应放行", i+1)
		}
	}
	if l.Allow("plugin:x", now) {
		t.Fatal("令牌耗尽后应拒绝")
	}
	if !l.Allow("plugin:x", now.Add(3*time.Second)) {
		t.Fatal("补充令牌后应放行")
	}
}

// ===== 持久化 =====

func openTestRepo(t *testing.T) *Repository {
	t.Helper()
	repo, err := Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func TestRepositoryCRUD(t *testing.T) {
	repo := openTestRepo(t)
	now := time.Now().UnixMilli()
	n := model.Notification{
		ID: "n1", Source: SourceSystem, Category: CategoryWarning, Priority: int(PriorityWeak),
		Lifecycle: LifecycleActionable, Title: "标题", Content: "正文", Level: "warning",
		CreatedAt: now, UpdatedAt: now, Status: StatusSent,
		Action: &model.NotificationAction{Type: "navigate", Target: "settings.index"},
	}
	if err := repo.Insert(n); err != nil {
		t.Fatalf("insert: %v", err)
	}
	items, err := repo.List(0)
	if err != nil || len(items) != 1 {
		t.Fatalf("list: %v %v", items, err)
	}
	if items[0].Action == nil || items[0].Action.Target != "settings.index" {
		t.Fatal("action 未正确往返")
	}
	if err := repo.MarkRead("n1", now); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	items, _ = repo.List(0)
	if !items[0].Read {
		t.Fatal("已读状态未生效")
	}
	if err := repo.Remove("n1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if count, _ := repo.Count(); count != 0 {
		t.Fatalf("删除后应为 0，实际 %d", count)
	}
}

func TestRepositoryPrune(t *testing.T) {
	repo := openTestRepo(t)
	now := time.Now()
	oldRead := now.AddDate(0, 0, -40).UnixMilli()
	oldUnread := now.AddDate(0, 0, -100).UnixMilli()
	oldProgress := now.Add(-48 * time.Hour).UnixMilli()
	recent := now.UnixMilli()

	rows := []model.Notification{
		{ID: "read-old", Source: SourceSystem, Category: CategoryInfo, Title: "a", CreatedAt: oldRead, UpdatedAt: oldRead, Read: true, Status: StatusSent},
		{ID: "unread-old", Source: SourceSystem, Category: CategoryInfo, Title: "b", CreatedAt: oldUnread, UpdatedAt: oldUnread, Status: StatusSent},
		{ID: "progress-old", Source: SourcePlugin + "vector", Category: CategoryProgress, Title: "c", CreatedAt: recent, UpdatedAt: oldProgress, Status: StatusSent},
		{ID: "fresh", Source: SourceSystem, Category: CategoryInfo, Title: "d", CreatedAt: recent, UpdatedAt: recent, Status: StatusSent},
	}
	for _, row := range rows {
		if err := repo.Insert(row); err != nil {
			t.Fatalf("insert %s: %v", row.ID, err)
		}
	}
	if _, err := repo.Prune(now.UnixMilli()); err != nil {
		t.Fatalf("prune: %v", err)
	}
	items, _ := repo.List(0)
	if len(items) != 1 || items[0].ID != "fresh" {
		t.Fatalf("老化后应只保留 fresh，实际 %+v", items)
	}
}

func TestMigrateJSON(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "notifications.json")
	legacy := []map[string]interface{}{
		{"id": "o1", "kind": "official", "title": "官方", "level": "info", "created_at": int64(1000)},
		{"id": "s1", "kind": "system", "title": "系统", "level": "warning", "created_at": int64(2000), "read": true},
	}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(jsonPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	repo, err := Open(filepath.Join(dir, "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	migrated, err := MigrateJSON(repo, jsonPath)
	if err != nil || migrated != 2 {
		t.Fatalf("migrate: %d %v", migrated, err)
	}
	if _, err := os.Stat(jsonPath + ".migrated"); err != nil {
		t.Fatal("迁移后应改名 .migrated")
	}
	items, _ := repo.List(0)
	if len(items) != 2 {
		t.Fatalf("迁移后应有 2 条，实际 %d", len(items))
	}
	var official model.Notification
	for _, it := range items {
		if it.ID == "o1" {
			official = it
		}
	}
	if official.Source != SourceOfficial || official.Priority != int(PrioritySilent) {
		t.Fatalf("官方 info 应 P1: %+v", official)
	}
}

// ===== 服务编排 =====

func newTestService(t *testing.T, settings model.NotifySettings, now time.Time) (*Service, *Repository, *fakeEmitter, *fakeNative) {
	t.Helper()
	repo := openTestRepo(t)
	emitter := &fakeEmitter{}
	native := &fakeNative{foreground: true}
	svc := NewService(repo, native, emitter, &fakeSettings{s: settings}, nil)
	svc.now = func() time.Time { return now }
	return svc, repo, emitter, native
}

func TestServiceP1SilentOnly(t *testing.T) {
	svc, repo, emitter, native := newTestService(t, model.DefaultNotifySettings(), time.Now())
	if _, err := svc.Push(context.Background(), PushRequest{
		Source: SourceSystem, EventKey: EventIndexCompleted, Title: "索引完成",
	}); err != nil {
		t.Fatalf("push: %v", err)
	}
	if len(emitter.toasts) != 0 || len(native.sent) != 0 {
		t.Fatal("P1 不应弹窗/发系统通知")
	}
	if count, _ := repo.Count(); count != 1 {
		t.Fatal("P1 应入库")
	}
}

func TestServiceP2QuietHours(t *testing.T) {
	settings := model.DefaultNotifySettings()
	settings.QuietHours = model.QuietHoursSettings{Enabled: true, Start: "22:00", End: "08:00", AllowStrong: true}
	now := time.Date(2026, 11, 4, 23, 0, 0, 0, time.Local)
	svc, _, emitter, native := newTestService(t, settings, now)

	_, _ = svc.Push(context.Background(), PushRequest{Source: SourceSystem, EventKey: EventIndexFailed, Title: "索引失败"})
	if len(emitter.toasts) != 0 || len(native.sent) != 0 {
		t.Fatal("P2 在勿扰时段应只入库")
	}

	_, _ = svc.Push(context.Background(), PushRequest{Source: SourceSystem, EventKey: EventDBUnavailable, Title: "主库损坏"})
	if len(native.sent) != 1 || len(emitter.toasts) != 1 {
		t.Fatal("P3 应穿透勿扰")
	}
}

func TestServiceMergeSameEvent(t *testing.T) {
	now := time.Now()
	svc, repo, _, _ := newTestService(t, model.DefaultNotifySettings(), now)
	req := PushRequest{Source: SourceSystem, EventKey: EventIndexFailed, Title: "索引失败", Content: "磁盘不可读"}
	for i := 0; i < 3; i++ {
		if _, err := svc.Push(context.Background(), req); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	items, _ := repo.List(0)
	if len(items) != 1 {
		t.Fatalf("窗口内应合并为 1 条，实际 %d", len(items))
	}
	if items[0].Occurrences != 3 {
		t.Fatalf("合并次数应为 3，实际 %d", items[0].Occurrences)
	}
}

func TestServiceProgressInPlace(t *testing.T) {
	settings := model.DefaultNotifySettings()
	settings.ProgressEnabled = true
	now := time.Now()
	svc, repo, _, _ := newTestService(t, settings, now)

	svc.now = func() time.Time { return now }
	if _, err := svc.Push(context.Background(), PushRequest{
		Source: SourcePlugin + "vector", EventKey: "vector.index.progress", Title: "索引中",
		GroupKey: "job-1", Progress: 10,
	}); err != nil {
		t.Fatalf("push: %v", err)
	}
	svc.now = func() time.Time { return now.Add(time.Minute) }
	if _, err := svc.Push(context.Background(), PushRequest{
		Source: SourcePlugin + "vector", EventKey: "vector.index.progress", Title: "索引中",
		GroupKey: "job-1", Progress: 30,
	}); err != nil {
		t.Fatalf("push 2: %v", err)
	}
	items, _ := repo.List(0)
	if len(items) != 1 {
		t.Fatalf("进度应原地更新，实际 %d 条", len(items))
	}
	if items[0].Progress != 30 {
		t.Fatalf("进度应为 30，实际 %d", items[0].Progress)
	}
}

func TestServiceSuppressedByMasterSwitch(t *testing.T) {
	settings := model.DefaultNotifySettings()
	settings.MasterEnabled = false
	svc, repo, _, _ := newTestService(t, settings, time.Now())
	if _, err := svc.Push(context.Background(), PushRequest{
		Source: SourceSystem, EventKey: EventIndexFailed, Title: "索引失败",
	}); err != ErrSuppressed {
		t.Fatalf("总开关关闭应返回 ErrSuppressed，实际 %v", err)
	}
	if count, _ := repo.Count(); count != 0 {
		t.Fatal("被拦截事件不应入库")
	}
}

func TestServiceSourceSwitch(t *testing.T) {
	settings := model.DefaultNotifySettings()
	settings.SourceSwitches["plugin"] = false
	svc, repo, _, _ := newTestService(t, settings, time.Now())
	if _, err := svc.Push(context.Background(), PushRequest{
		Source: SourcePlugin + "vector", EventKey: "vector.index.progress", Title: "进度", Progress: 10,
	}); err != ErrSuppressed {
		t.Fatalf("来源关闭应返回 ErrSuppressed，实际 %v", err)
	}
	if count, _ := repo.Count(); count != 0 {
		t.Fatal("来源关闭不应入库")
	}
}
