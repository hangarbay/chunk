package store

import (
	"errors"
	"testing"
	"time"
)

func TestBridgeHeartbeatLifecycle(t *testing.T) {
	s := openTest(t)
	row := BridgeRow{ID: "b1", PID: 42, CWD: "/repo", Author: "agent", BoundTo: "sess-9",
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		SeenAt:    time.Now().UTC().Format(time.RFC3339Nano)}
	if err := s.UpsertBridge(row); err != nil {
		t.Fatal(err)
	}
	live, err := s.FetchLiveBridges(10 * time.Second)
	if err != nil || len(live) != 1 || live[0].ID != "b1" || live[0].Author != "agent" {
		t.Fatalf("live = %+v err %v", live, err)
	}
	// heartbeat refresh keeps it visible
	row.SeenAt = time.Now().UTC().Format(time.RFC3339Nano)
	row.CWD = "/repo/deeper"
	if err := s.UpsertBridge(row); err != nil {
		t.Fatal(err)
	}
	live, _ = s.FetchLiveBridges(10 * time.Second)
	if len(live) != 1 || live[0].CWD != "/repo/deeper" || live[0].BoundTo != "sess-9" {
		t.Fatalf("heartbeat did not update: %+v", live)
	}
	// staleness hides it without any delete
	live, _ = s.FetchLiveBridges(0)
	if len(live) != 0 {
		t.Fatalf("stale row visible: %+v", live)
	}
}

func TestBindRequestRoundTrip(t *testing.T) {
	s := openTest(t)
	if _, err := s.FetchBindRequest("b1"); err == nil {
		t.Fatal("empty store returned a request")
	}
	if err := s.PutBindRequest(BindRequest{BridgeID: "b1", SessionID: "sess-1",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	req, err := s.FetchBindRequest("b1")
	if err != nil || req.SessionID != "sess-1" {
		t.Fatalf("req = %+v err %v", req, err)
	}
	// replacement semantics
	if err := s.PutBindRequest(BindRequest{BridgeID: "b1", SessionID: "sess-2"}); err != nil {
		t.Fatal(err)
	}
	req, _ = s.FetchBindRequest("b1")
	if req.SessionID != "sess-2" {
		t.Fatalf("request not replaced: %+v", req)
	}
	if err := s.DeleteBindRequest("b1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FetchBindRequest("b1"); err == nil {
		t.Fatal("request survived delete")
	}
}

func TestMigrateV1KeepsNotes(t *testing.T) {
	// hand-build a v1 database: sessions + notes + meta=1, no bridges table
	path := t.TempDir() + "/v1.db"
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// downgrade the stamp to simulate a v1 database from an older build
	if err := s.write(`INSERT INTO meta(key, value) VALUES('schema_version','1')
		ON CONFLICT(key) DO UPDATE SET value='1'`); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteNoteBatch([]NoteRow{{ID: "n1", RepoRoot: "/repo", DiffKey: "diff",
		Author: "user", Classification: ClassLocal, FilePath: "a.go", Side: SideNew,
		StartLine: 1, EndLine: 1, Body: "keep me", CreatedAt: time.Now().UTC().Format(time.RFC3339)}}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	reopened, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("v1 upgrade refused: %v", err)
	}
	defer reopened.Close()
	notes, err := reopened.FetchNotes("/repo", "diff", nil, nil)
	if err != nil || len(notes) != 1 || notes[0].Body != "keep me" {
		t.Fatalf("notes lost in migration: %+v err %v", notes, err)
	}
	version, err := reopened.version()
	if err != nil || version != SchemaVersion {
		t.Fatalf("version = %d err %v", version, err)
	}
}

func TestBridgeBindStateMigratesFromV2(t *testing.T) {
	s := openTest(t)
	// simulate the v2 layout: no bound_to column, older stamp
	if _, err := s.db.Exec(`ALTER TABLE bridges DROP COLUMN bound_to`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '2' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	// a v2-era bridge row, inserted without the column
	if _, err := s.db.Exec(`INSERT INTO bridges (id, pid, cwd, author, started_at, seen_at)
		VALUES ('b-old', 1, '/x', 'a', 't', ?)`,
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(s.path, Options{})
	if err != nil {
		t.Fatalf("v2 reopen: %v", err)
	}
	defer reopened.Close()
	if err := reopened.UpsertBridge(BridgeRow{ID: "b-new", PID: 2, CWD: "/y", Author: "a",
		BoundTo: "sess-1", StartedAt: "t", SeenAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatalf("bound_to after migration: %v", err)
	}
	live, _ := reopened.FetchLiveBridges(10 * time.Second)
	if len(live) != 2 || live[1].BoundTo != "sess-1" {
		t.Fatalf("rows = %+v", live)
	}
}

func TestHarnessBindingRoundTrip(t *testing.T) {
	s := openTest(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	seed := func(id string, bound string) {
		t.Helper()
		if err := s.UpsertBridge(BridgeRow{ID: id, PID: 1, CWD: "/x", Author: "agent",
			Harness: "crush", BoundTo: bound, StartedAt: now, SeenAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	seed("b1", "s1")
	seed("b2", "s1")
	seed("b3", "s2")
	live, _ := s.FetchLiveBridges(10 * time.Second)
	if len(live) != 3 || live[0].Harness != "crush" || live[0].BoundTo != "s1" {
		t.Fatalf("rows = %+v", live)
	}
	if err := s.ClearBridgeBinding("b2"); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearBridgeBindings("s1"); err != nil {
		t.Fatal(err)
	}
	live, _ = s.FetchLiveBridges(10 * time.Second)
	for _, row := range live {
		if row.BoundTo != "" && row.ID != "b3" {
			t.Fatalf("binding not cleared: %+v", row)
		}
		if row.ID == "b3" && row.BoundTo != "s2" {
			t.Fatalf("unrelated session binding cleared: %+v", row)
		}
	}
	// pending connect requests for a closed session are dropped with it
	if err := s.PutBindRequest(BindRequest{BridgeID: "b1", SessionID: "s1", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBindRequestsForSession("s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FetchBindRequest("b1"); !errors.Is(err, ErrNoBindRequest) {
		t.Fatalf("bind request survived session close: %v", err)
	}
	// the retired unbind table is cleared by session close too
	if _, err := s.db.Exec(`INSERT INTO unbind_requests (bridge_id, session_id, created_at) VALUES ('b1', 's1', ?)`, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLegacyUnbindRequests("s1"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM unbind_requests WHERE session_id = 's1'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("legacy unbind rows = %d", count)
	}
}

func TestMigrateV3AddsHarness(t *testing.T) {
	s := openTest(t)
	if _, err := s.db.Exec(`ALTER TABLE bridges DROP COLUMN harness`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '3' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(s.path, Options{})
	if err != nil {
		t.Fatalf("v3 reopen: %v", err)
	}
	defer reopened.Close()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := reopened.UpsertBridge(BridgeRow{ID: "b", PID: 1, CWD: "/x", Author: "a",
		Harness: "crush", StartedAt: now, SeenAt: now}); err != nil {
		t.Fatalf("harness after migration: %v", err)
	}
}
