package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chunk.db")
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sessionRow(id string) SessionRow {
	return SessionRow{
		ID: id, RepoRoot: "/repo/x", SessionPath: "/repo/x",
		PID: 4242, Socket: filepath.Join(os.TempDir(), id+".sock"),
		Build: "build-1", State: StateActive, Epoch: 1,
		StartedAt: "2026-12-13T00:00:00Z",
	}
}

func noteRow(id string) NoteRow {
	return NoteRow{
		ID: id, RepoRoot: "/repo/x", DiffKey: "diff-1", Author: "agent",
		Classification: ClassLocal, FilePath: "a.go", Side: SideNew,
		StartLine: 10, EndLine: 12, Body: "guard this",
		CreatedAt: "2026-12-13T00:01:00Z",
	}
}

func TestOpenCreatesOwnerOnlyPerms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "chunk.db")
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	s.Close()
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir perms = %v, want 700", di.Mode().Perm())
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("db perms = %v, want 600", fi.Mode().Perm())
	}
}

func TestDefaultPathMatchesHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	want := filepath.Join(home, ".chunk", "chunk.db")
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
}

func TestReopenIsStable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chunk.db")
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s2, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	rows, err := s2.FetchSessions("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "A" {
		t.Fatalf("rows after reopen = %+v", rows)
	}
}

func TestNewerSchemaRefusesWritesKeepsReads(t *testing.T) {
	s := openTest(t)
	if err := s.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(s.Path(), Options{})
	if err != nil {
		t.Fatalf("open newer: %v", err)
	}
	defer reopened.Close()
	if reopened.Writable() {
		t.Error("newer schema must not report writable")
	}
	if err := reopened.UpsertSession(sessionRow("B")); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("write err = %v, want ErrVersionMismatch", err)
	}
	if err := reopened.WriteNoteBatch([]NoteRow{noteRow("n1")}); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("note batch err = %v, want ErrVersionMismatch", err)
	}
	err = reopened.SavePreferences([]PreferenceRow{{Scope: ScopeGlobal, Key: "theme", Value: "x", UpdatedAt: "now"}})
	if !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("prefs err = %v, want ErrVersionMismatch", err)
	}
	rows, err := reopened.FetchSessions("", "")
	if err != nil || len(rows) != 1 {
		t.Errorf("reads must survive: rows=%v err=%v", rows, err)
	}
}

func TestOlderSchemaMigratesInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chunk.db")
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// simulate a v1 database: older stamp, no bridge tables
	if _, err := s.db.Exec(`UPDATE meta SET value = '1' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE bridges`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE bind_requests`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("older schema open err = %v, want successful migration", err)
	}
	defer reopened.Close()
	if version, err := reopened.version(); err != nil || version != SchemaVersion {
		t.Fatalf("version after migration = %d err %v, want %d", version, err, SchemaVersion)
	}
	// a newer schema still refuses writes
	if _, err := reopened.db.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	newerPath := path
	reopened.Close()
	blocked, err := Open(newerPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close()
	if blocked.Writable() {
		t.Fatal("newer schema must open read-only")
	}
	if err := blocked.UpsertBridge(BridgeRow{ID: "b"}); !errors.Is(err, ErrUnwritable) && err != nil {
		if !errors.Is(err, ErrVersionMismatch) {
			t.Fatalf("write to newer schema err = %v", err)
		}
	}
}

func TestBusyTimeoutUnderContention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chunk.db")
	a, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE sessions SET epoch = epoch + 1 WHERE id = 'A'`); err != nil {
		t.Fatal(err)
	}
	b, err := Open(path, Options{BusyTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	start := time.Now()
	err = b.UpsertSession(sessionRow("B"))
	if !errors.Is(err, ErrBusyTimeout) {
		t.Fatalf("contended write err = %v, want ErrBusyTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("busy wait overshot bound: %v", elapsed)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := b.UpsertSession(sessionRow("B")); err != nil {
		t.Fatalf("write after lock release: %v", err)
	}
}
