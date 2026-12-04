package pickup

import (
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
)

// TestNotesOutboxTracksLocalWrites 本地写入后必须进 outbox，rev 单调递增，正文按 id 回查。
func TestNotesOutboxTracksLocalWrites(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("open notes: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	note, err := st.Create("标题", "第一版正文", "tag")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	entries, err := st.PendingNotesOutbox()
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	if len(entries) != 1 || entries[0].LocalID != note.ID || entries[0].Op != data.OpUpsert {
		t.Fatalf("unexpected outbox: %+v", entries)
	}
	if entries[0].Rev != 1 {
		t.Fatalf("first rev=%d want 1", entries[0].Rev)
	}
	recs, overflow := st.buildPushRecords(entries)
	if len(overflow) != 0 || len(recs) != 1 || recs[0].Content != "第一版正文" {
		t.Fatalf("push record mismatch: %+v overflow=%v", recs, overflow)
	}

	if err := st.Save(note.ID, "标题", "第二版正文", "tag"); err != nil {
		t.Fatalf("save: %v", err)
	}
	entries, _ = st.PendingNotesOutbox()
	latest := notesSelectLatest(entries)
	if len(latest) != 1 || latest[0].Rev != 2 {
		t.Fatalf("latest entry rev=%d want 2", latest[0].Rev)
	}
	recs, _ = st.buildPushRecords(latest)
	if recs[0].Content != "第二版正文" {
		t.Fatalf("content after save=%q", recs[0].Content)
	}
}

// TestNotesApplyRemoteMergesAndSkipsPending 远端合并不覆盖仍有本地变更的笔记，软删同步删除。
func TestNotesApplyRemoteMergesAndSkipsPending(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("open notes: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().Format(time.RFC3339)

	applied, removed, err := st.ApplyNotesRemote([]data.PullRecord{{
		LocalID: "remote-1", Title: "远端标题", Content: "远端正文", Tags: "x",
		Meta:      []byte(`{"pinned":true,"kb_state":true,"kb_id":"kb1","doc_id":"d1"}`),
		Rev:       2,
		CreatedAt: now, UpdatedAt: now,
	}}, "cursor-1")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied != 1 || removed != 0 {
		t.Fatalf("applied=%d removed=%d", applied, removed)
	}
	if st.PullCursor() != "cursor-1" {
		t.Fatalf("cursor=%q", st.PullCursor())
	}
	got, err := st.Get("remote-1")
	if err != nil {
		t.Fatalf("get remote: %v", err)
	}
	if got.Content != "远端正文" || !got.Pinned || !got.KBState || got.KBID != "kb1" || got.DocID != "d1" {
		t.Fatalf("remote merge mismatch: %+v", got)
	}

	// 本地有未推送变更：远端记录必须跳过（outbox 优先）
	local, err := st.Create("本地标题", "本地正文", "")
	if err != nil {
		t.Fatalf("create local: %v", err)
	}
	if _, _, err := st.ApplyNotesRemote([]data.PullRecord{{
		LocalID: local.ID, Title: "远端覆盖", Content: "远端覆盖正文", Rev: 99,
		CreatedAt: now, UpdatedAt: now,
	}}, ""); err != nil {
		t.Fatalf("apply pending: %v", err)
	}
	got, err = st.Get(local.ID)
	if err != nil || got.Title != "本地标题" {
		t.Fatalf("pending local note overwritten: %+v err=%v", got, err)
	}

	// 远端软删：本地行与 outbox 无关时移除
	_, removed, err = st.ApplyNotesRemote([]data.PullRecord{{
		LocalID: "remote-1", Deleted: true, Rev: 3, UpdatedAt: now,
	}}, "")
	if err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed=%d want 1", removed)
	}
	if _, err := st.Get("remote-1"); err == nil {
		t.Fatal("remote-1 should be deleted")
	}
}

// TestNotesDeleteForeverEnqueuesDelete 彻底删除在删行前登记 delete，正文不再参与推送。
func TestNotesDeleteForeverEnqueuesDelete(t *testing.T) {
	st, err := OpenNotes(t.TempDir())
	if err != nil {
		t.Fatalf("open notes: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	note, err := st.Create("t", "body", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := st.DeleteForever(note.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	entries, _ := st.PendingNotesOutbox()
	latest := notesSelectLatest(entries)
	if len(latest) != 1 || latest[0].Op != data.OpDelete || latest[0].LocalID != note.ID {
		t.Fatalf("delete not enqueued: %+v", latest)
	}
	recs, _ := st.buildPushRecords(latest)
	if len(recs) != 1 || recs[0].Op != data.OpDelete {
		t.Fatalf("push record should be delete: %+v", recs)
	}
}
