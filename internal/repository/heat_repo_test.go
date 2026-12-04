package repository

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
)

func newTestHeatRepo(t *testing.T) *HeatRepo {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "heat.db"))
	if err != nil {
		t.Fatalf("open pebble: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewHeatRepo(db)
}

func TestCanonicalKey_Normalization(t *testing.T) {
	base := CanonicalKey(`D:\Docs\Plan.MD`)
	if base == "" {
		t.Fatal("CanonicalKey returned empty")
	}
	same := []string{
		`d:\docs\plan.md`,
		`D:/Docs/Plan.MD`,
		`\\?\D:\Docs\Plan.MD`,
		`  D:\Docs\Plan.MD  `,
		`D:\Docs\sub\..\Plan.MD`,
	}
	for _, p := range same {
		if got := CanonicalKey(p); got != base {
			t.Errorf("CanonicalKey(%q) = %s, want %s", p, got, base)
		}
	}
	if got := CanonicalKey(`D:\Docs\Plan2.MD`); got == base {
		t.Error("different paths must not share the same key")
	}
	if got := CanonicalKey("   "); got != "" {
		t.Errorf("blank path key = %q, want empty", got)
	}
	if len(base) != 32 {
		t.Errorf("key length = %d, want 32 hex chars", len(base))
	}
}

func TestSplitVolumePath(t *testing.T) {
	drive, rel := SplitVolumePath(`d:\docs\a.md`)
	if drive != "D" || rel != `\docs\a.md` {
		t.Errorf("SplitVolumePath = (%q, %q), want (D, \\docs\\a.md)", drive, rel)
	}
	drive, rel = SplitVolumePath(`relative\path.md`)
	if drive != "" || rel != `relative\path.md` {
		t.Errorf("no-volume path = (%q, %q)", drive, rel)
	}
}

func TestAppendHeatVariant(t *testing.T) {
	var paths []string
	steps := []struct {
		path      string
		wantAdded bool
	}{
		{`D:\a.md`, true},
		{`d:\A.md`, true}, // 大小写不同 = 另一条原始变体
		{`D:\a.md`, false},
	}
	for _, s := range steps {
		var added, overflow bool
		paths, added, overflow = AppendHeatVariant(paths, s.path)
		if added != s.wantAdded || overflow {
			t.Errorf("AppendHeatVariant(%q) = (added=%v, overflow=%v), want (%v, false)",
				s.path, added, overflow, s.wantAdded)
		}
	}
	if len(paths) != 2 {
		t.Fatalf("variants = %v, want 2 (duplicate dropped)", paths)
	}

	for i := 0; len(paths) < heatMaxPathVariants; i++ {
		var added bool
		paths, added, _ = AppendHeatVariant(paths, fmt.Sprintf(`E:\v%d.md`, i))
		if !added {
			t.Fatalf("append rejected before reaching limit at %d", i)
		}
	}
	_, added, overflow := AppendHeatVariant(paths, `E:\zzz.md`)
	if added || !overflow {
		t.Errorf("beyond limit: added=%v overflow=%v, want false/true", added, overflow)
	}
}

func TestHeatRepo_ApplyGetScan(t *testing.T) {
	repo := newTestHeatRepo(t)

	hash := CanonicalKey(`D:\docs\a.md`)
	if key := BuildFileHeatKey(hash); key != PrefixFileHeat+hash {
		t.Fatalf("unexpected key %q", key)
	}
	entry := &HeatEntry{
		Key:          hash,
		Paths:        []string{`D:\docs\a.md`, `d:\docs\A.MD`},
		Drive:        "D",
		VolumeSerial: "A1B2C3D4",
		RelPath:      `\docs\a.md`,
		Times:        []int64{1000, 2000},
		Weights:      []float32{0.1, 1.0},
		Score:        0.5,
		UpdatedAt:    2000,
	}
	if err := repo.Apply([]*HeatEntry{entry}, nil); err != nil {
		t.Fatalf("apply: %v", err)
	}

	got, err := repo.Get(hash)
	if err != nil || got == nil {
		t.Fatalf("get: %v (entry=%v)", err, got)
	}
	if got.Key != hash || got.VolumeSerial != "A1B2C3D4" || len(got.Paths) != 2 {
		t.Errorf("unexpected entry: %+v", got)
	}
	if len(got.Times) != 2 || got.Weights[1] != 1.0 {
		t.Errorf("times/weights not preserved: %+v", got)
	}

	entry2 := &HeatEntry{Key: CanonicalKey(`D:\docs\b.md`), Paths: []string{`D:\docs\b.md`}, Times: []int64{3000}}
	if err := repo.Apply([]*HeatEntry{entry2}, nil); err != nil {
		t.Fatalf("apply2: %v", err)
	}
	all, err := repo.ScanAll()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("scan returned %d entries, want 2", len(all))
	}
	for _, e := range all {
		if e.Key == "" {
			t.Error("scan must restore key from pebble key")
		}
	}

	if err := repo.Apply(nil, []string{hash}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, _ := repo.Get(hash); got != nil {
		t.Error("entry should be deleted")
	}
}

func TestHeatRepo_GetMissing(t *testing.T) {
	repo := newTestHeatRepo(t)
	got, err := repo.Get(CanonicalKey(`D:\nope.md`))
	if err != nil || got != nil {
		t.Fatalf("missing entry = (%v, %v), want (nil, nil)", got, err)
	}
}
