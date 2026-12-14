package bridge

import (
	"testing"

	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"encoding/json"
	"sync"
)

// stubSession hosts a minimal but real control API for bridge tests.
type stubSession struct {
	mu    sync.Mutex
	row   store.SessionRow
	epoch int
}

func newStubSession(t *testing.T, socket string) (*stubSession, *session.Server) {
	t.Helper()
	return newStubSessionTracking(t, socket, nil)
}

// newStubSessionTracking is newStubSession with an optional binding callback,
// so tests can watch what the bridge announces to the session.
func newStubSessionTracking(t *testing.T, socket string, onBinding func(session.Binding)) (*stubSession, *session.Server) {
	t.Helper()
	st := &stubSession{row: store.SessionRow{
		ID: "sess-live", RepoRoot: "/repo", SessionPath: "/repo", PID: 42,
		Socket: socket, Build: session.Build, State: store.StateActive, Epoch: 2,
	}}
	srv, err := session.NewServer(st, onBinding)
	if err != nil {
		t.Fatalf("stub server: %v", err)
	}
	go srv.Serve()
	t.Cleanup(srv.Close)
	return st, srv
}

func (s *stubSession) Context() (map[string]any, error) { return map[string]any{}, nil }

func (s *stubSession) Export(includePatch, includeNotes bool) (map[string]any, error) {
	return map[string]any{"files": []any{
		map[string]any{"path": "main.go", "additions": 1, "deletions": 0, "hunks": 1},
		map[string]any{"path": "util.go", "additions": 2, "deletions": 1, "hunks": 1},
	}}, nil
}

func (s *stubSession) Navigate(session.NavigateTarget) error                { return nil }
func (s *stubSession) Reload(session.ReloadCommand) error                   { return nil }
func (s *stubSession) ApplyNotes(json.RawMessage) error                     { return nil }
func (s *stubSession) RemoveNote(string) error                              { return nil }
func (s *stubSession) PostChat(string, string) error                        { return nil }
func (s *stubSession) ListNotes(string, string) ([]session.NoteView, error) { return nil, nil }
func (s *stubSession) ClearNotes(string, bool, bool) (map[string]any, error) {
	return map[string]any{}, nil
}
func (s *stubSession) AddMark(session.MarkRange) (map[string]any, error) {
	return map[string]any{}, nil
}
func (s *stubSession) ClearMarks(string) (map[string]any, error) { return map[string]any{}, nil }
func (s *stubSession) AddNote(session.NoteHandle, string, string) (map[string]any, error) {
	return map[string]any{"note_id": "note-x"}, nil
}
func (s *stubSession) CurrentEpoch() int { return s.epoch }
func (s *stubSession) Row() store.SessionRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row
}
func (s *stubSession) SetWriter(pid int) {
	s.mu.Lock()
	s.row.WriterPID = pid
	s.mu.Unlock()
}
