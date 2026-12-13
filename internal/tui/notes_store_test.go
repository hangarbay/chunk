package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"chunk/internal/store"
)

const notePatch = `diff --git a/a.go b/a.go
index 111..222 100644
--- a/a.go
+++ b/a.go
@@ -1,3 +1,4 @@
 keep
-old
+new1
+new2
`

func openNoteStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func anchoredModel(st *store.Store) *reviewModel {
	m := newReviewModel([]byte(notePatch), false)
	m.attachNotes(st, "/repo/x", "diff")
	return &m
}

func addTopLevelNote(t *testing.T, m *reviewModel, start, end int, body string) reviewNote {
	t.Helper()
	m.selectionStart, m.selectionEnd, m.selectionActive = start, end, true
	m.noteDraft = body
	m.replyParent = ""
	m.saveNote()
	if len(m.notes) == 0 {
		t.Fatal("note was not created")
	}
	return m.notes[len(m.notes)-1]
}

func TestNotePersistsOnSave(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	addTopLevelNote(t, m, 7, 8, "guard this")

	rows, err := st.FetchNotes("/repo/x", "diff", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	row := rows[0]
	if row.FilePath != "a.go" || row.Side != store.SideNew || row.StartLine != 2 || row.EndLine != 3 {
		t.Fatalf("anchor mapping lost: %+v", row)
	}
	if row.Classification != store.ClassLocal || row.Body != "guard this" {
		t.Fatalf("fields lost: %+v", row)
	}
}

func TestOldSideNoteUsesOldRange(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	addTopLevelNote(t, m, 6, 6, "removed too eagerly")
	rows, _ := st.FetchNotes("/repo/x", "diff", nil, nil)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Side != store.SideOld || rows[0].StartLine != 2 || rows[0].EndLine != 2 {
		t.Fatalf("old-side mapping lost: %+v", rows[0])
	}
}

func TestNotesReloadAcrossSessions(t *testing.T) {
	st := openNoteStore(t)
	first := anchoredModel(st)
	parent := addTopLevelNote(t, first, 7, 8, "parent")
	first.replyParent = parent.id
	first.noteDraft = "reply"
	first.saveNote()
	if len(first.notes) != 2 {
		t.Fatalf("reply not created: %+v", first.notes)
	}

	second := anchoredModel(st)
	if len(second.notes) != 2 {
		t.Fatalf("notes did not reload: %+v", second.notes)
	}
	loaded := map[string]reviewNote{}
	for _, n := range second.notes {
		loaded[n.id] = n
	}
	back := loaded[parent.id]
	if back.filePath != "a.go" || back.start != 7 || back.end != 8 {
		t.Fatalf("re-anchor lost: %+v", back)
	}
	if back.newStart != 2 || back.newEnd != 3 {
		t.Fatalf("new-side range lost: %+v", back)
	}
	if loaded["note-2"].replyTo != parent.id {
		t.Fatalf("thread lost: %+v", second.notes)
	}
}

func TestNextNoteIDSkipsLoaded(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	addTopLevelNote(t, m, 6, 6, "one")
	restarted := anchoredModel(st)
	fresh := addTopLevelNote(t, restarted, 7, 7, "two")
	if fresh.id != "note-2" {
		t.Fatalf("new note id = %q, want note-2 (no collision with loaded)", fresh.id)
	}
}

func TestNoteDeleteRemovesFromStore(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	parent := addTopLevelNote(t, m, 5, 6, "parent")
	m.replyParent = parent.id
	m.noteDraft = "reply"
	m.saveNote()
	m.selectedNote = parent.id

	before := len(m.notes)
	m.deleteFocusedNote()
	if len(m.notes) != before-2 {
		t.Fatalf("thread not removed in memory: %+v", m.notes)
	}
	rows, _ := st.FetchNotes("/repo/x", "diff", nil, nil)
	if len(rows) != 0 {
		t.Fatalf("deleted notes remain in store: %+v", rows)
	}
}

func TestNoteEditPersists(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	note := addTopLevelNote(t, m, 6, 7, "draft")
	m.editingNoteID = note.id
	m.noteDraft = "final"
	m.applyNoteEdit()
	rows, _ := st.FetchNotes("/repo/x", "diff", nil, nil)
	if len(rows) != 1 || rows[0].Body != "final" {
		t.Fatalf("edit not persisted: %+v", rows)
	}
}

func TestRefreshDropRemovesFromStore(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	addTopLevelNote(t, m, 5, 5, "anchored on -old")
	m.reload = func() ([]byte, error) {
		return []byte("diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1,2 +1,2 @@\n keep\n still here\n"), nil
	}
	m.refresh()
	if len(m.notes) != 0 {
		t.Fatalf("incompatible note kept: %+v", m.notes)
	}
	rows, _ := st.FetchNotes("/repo/x", "diff", nil, nil)
	if len(rows) != 0 {
		t.Fatalf("dropped note kept in store: %+v", rows)
	}
}

func TestNotesScopedToDiffKey(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	addTopLevelNote(t, m, 7, 7, "working tree only")
	other := newReviewModel([]byte(notePatch), false)
	other.attachNotes(st, "/repo/x", "show HEAD~1")
	if len(other.notes) != 0 {
		t.Fatalf("notes leaked across diff keys: %+v", other.notes)
	}
	wrongRepo := newReviewModel([]byte(notePatch), false)
	wrongRepo.attachNotes(st, "/repo/y", "diff")
	if len(wrongRepo.notes) != 0 {
		t.Fatalf("notes leaked across repos: %+v", wrongRepo.notes)
	}
}

func TestStorelessNotesStayInMemory(t *testing.T) {
	m := newReviewModel([]byte(notePatch), false)
	note := addTopLevelNote(t, &m, 6, 7, "ephemeral")
	if note.id != "note-1" || len(m.notes) != 1 {
		t.Fatalf("storeless flow broken: %+v", m.notes)
	}
	m.forgetNotes([]string{note.id})
	if m.notice != "" {
		t.Fatalf("storeless delete must no-op: %q", m.notice)
	}
	if len(m.notes) != 1 {
		t.Fatal("storeless delete changed memory")
	}
}

func TestUnanchorableRowSkipped(t *testing.T) {
	st := openNoteStore(t)
	err := st.WriteNoteBatch([]store.NoteRow{{
		ID: "ghost", RepoRoot: "/repo/x", DiffKey: "diff", Author: "user",
		Classification: store.ClassLocal, FilePath: "missing.go",
		Side: store.SideNew, StartLine: 99, EndLine: 100, Body: "gone",
		CreatedAt: "2026-12-13T00:00:00Z",
	}})
	if err != nil {
		t.Fatal(err)
	}
	m := anchoredModel(st)
	if len(m.notes) != 0 {
		t.Fatalf("row with no anchor must not load: %+v", m.notes)
	}
}

func TestPersistFailureSurfaces(t *testing.T) {
	st := openNoteStore(t)
	m := anchoredModel(st)
	note := addTopLevelNote(t, m, 6, 6, "first")
	st.Close()
	note.id = "ghost"
	m.persistNotes(note)
	if m.notice == "" {
		t.Fatalf("closed store must surface a notice, got %q", m.notice)
	}
}

func TestBannerCopyTracksPersistence(t *testing.T) {
	ephemeral := newReviewModel([]byte(notePatch), false)
	ephemeral.notes = []reviewNote{{id: "note-1", body: "x", start: 5, end: 5}}
	text := ephemeral.bannerRow(80)
	if !strings.Contains(text, "1 note pending") || !strings.Contains(text, "quitting discards them") {
		t.Errorf("storeless banner = %q", text)
	}
	st := openNoteStore(t)
	persistent := anchoredModel(st)
	persistent.notes = []reviewNote{{id: "note-1", body: "x", start: 5, end: 5}}
	text = persistent.bannerRow(80)
	if !strings.Contains(text, "1 note pending") || !strings.Contains(text, "saved to chunk.db") {
		t.Errorf("persistent banner = %q", text)
	}
	if strings.Contains(text, "discards") {
		t.Errorf("persisted banner must not claim discard: %q", text)
	}
}
