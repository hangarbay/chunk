package session

import (
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/testkit"
	"net"
	"testing"
	"time"
)

func openTempStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir()+"/chunk.db", store.Options{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedRow(t *testing.T, st *store.Store, id, repo, socket string) {
	t.Helper()
	err := st.UpsertSession(store.SessionRow{
		ID: id, RepoRoot: repo, SessionPath: repo, PID: 42, Socket: socket,
		Build: Build, State: store.StateActive, Epoch: 1,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func listenFakeSocket(t *testing.T) string {
	t.Helper()
	path := testkit.SocketPath(t, "live.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return path
}

func TestDiscoverPrunesDeadRowsAndKeepsLive(t *testing.T) {
	st := openTempStore(t)
	dead := t.TempDir() + "/dead.sock"
	live := listenFakeSocket(t)
	seedRow(t, st, "dead-1", "/repo/a", dead)
	seedRow(t, st, "live-1", "/repo/a", live)
	seedRow(t, st, "other-1", "/repo/b", live)

	candidates, err := Discover(st, "/repo/a")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Row.ID != "live-1" {
		t.Fatalf("candidates = %+v, want only live-1", candidates)
	}
	remaining, err := st.FetchSessions("/repo/a", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range remaining {
		if row.ID == "dead-1" {
			t.Fatal("dead row was not pruned during the scan")
		}
	}
	if len(remaining) != 1 {
		t.Fatalf("repo rows after prune = %d, want 1", len(remaining))
	}
}

func TestResolveAmbiguousNamesCandidates(t *testing.T) {
	live := listenFakeSocket(t)
	live2 := listenFakeSocket(t)
	candidates := []Candidate{
		{Row: store.SessionRow{ID: "x", Socket: live}},
		{Row: store.SessionRow{ID: "y", Socket: live2}},
	}
	_, err := Resolve(candidates, "")
	op, ok := AsOpError(err)
	if !ok || op.Kind != ErrAmbiguous {
		t.Fatalf("err = %v, want ambiguous_session", err)
	}
	want, err := Resolve(candidates, "y")
	if err != nil || want.Row.ID != "y" {
		t.Fatalf("explicit id resolve = %+v err %v", want, err)
	}
}

func TestResolveNoMatches(t *testing.T) {
	_, err := Resolve(nil, "")
	op, ok := AsOpError(err)
	if !ok || op.Kind != ErrUnknownSession {
		t.Fatalf("err = %v, want unknown_session", err)
	}
}
