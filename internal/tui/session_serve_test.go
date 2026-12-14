package tui

import (
	"strings"

	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/testkit"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const reviewPatch = `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,3 +1,4 @@
 package main
+import "x"
 func main() {
 }
`

// inlineLoop drives the review model synchronously for headless tests: one
// mutex guarantees the same total order the real event loop would give.
type inlineLoop struct {
	mu    sync.Mutex
	model *reviewModel
}

func (l *inlineLoop) Send(message tea.Msg) {
	l.mu.Lock()
	defer l.mu.Unlock()
	updated, _ := l.model.Update(message)
	*l.model = updated.(reviewModel)
}

// Write mutates the model under the loop lock.
func (l *inlineLoop) Write(fn func(m *reviewModel)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(l.model)
}

// Read runs fn under the loop lock so field reads stay race-free.
func (l *inlineLoop) Read(fn func(m *reviewModel)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(l.model)
}

func newSessionFixture(t *testing.T) (*inlineLoop, *sessionService, *session.Server) {
	t.Helper()
	socket := testkit.SocketPath(t, "sess-test.sock")
	dir, err := os.MkdirTemp("", "chunkfix")
	if err != nil {
		t.Fatal(err)
	}
	// SQLite's WAL teardown can race the removal; retry instead of flaking.
	t.Cleanup(func() {
		for attempt := 0; attempt < 20; attempt++ {
			if err := os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	st, err := store.Open(filepath.Join(dir, "chunk.db"), store.Options{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	model := newReviewModel([]byte(reviewPatch), false)
	model.reload = func() ([]byte, error) { return []byte(reviewPatch), nil }
	model.attachStore(st)
	model.attachNotes(st, "/repo", "diff")
	_ = model.View() // settle width defaults
	row := store.SessionRow{
		ID: "sess-test", RepoRoot: "/repo", SessionPath: "/repo", PID: os.Getpid(),
		Socket: socket, Build: session.Build,
		State: store.StateOpening, Epoch: 0,
		StartedAt: nowStamp(),
	}
	if err := st.UpsertSession(row); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	service := &sessionService{st: st, row: row}
	loop := &inlineLoop{model: &model}
	service.sender.Store(loop)
	srv, err := session.NewServer(service, func(update session.Binding) {
		loop.Send(agentBindingMsg(update))
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	model.eventSink = func(event session.Event) { srv.Publish(event) }
	model.revokeBridge = srv.Revoke
	model.unblockBridge = srv.Unblock
	go srv.Serve()
	t.Cleanup(srv.Close)
	return loop, service, srv
}

func TestControlAddNotePersistsAndEmits(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	hand, err := client.Handshake(testCtx())
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if hand.Role != "writer" {
		t.Fatalf("role = %q, want writer", hand.Role)
	}
	data, err := client.AddNote(testCtx(), session.NoteHandle{File: "main.go", Side: "new", Start: 2, End: 2}, "import is new", "agent", hand.Epoch)
	if err != nil {
		t.Fatalf("add note: %v", err)
	}
	noteID, _ := data["note_id"].(string)
	if noteID == "" {
		t.Fatalf("note id missing: %+v", data)
	}
	service.mu.Lock()
	epoch := service.row.Epoch
	service.mu.Unlock()
	if epoch != 0 {
		t.Fatalf("note add must not bump the epoch, got %d", epoch)
	}
	rows, err := service.st.FetchNotes("/repo", "diff", nil, nil)
	if err != nil || len(rows) != 1 {
		t.Fatalf("store rows = %d err %v, want 1", len(rows), err)
	}
	if rows[0].Author != "agent" || rows[0].StartLine != 2 {
		t.Fatalf("row = %+v", rows[0])
	}
	loop.Read(func(m *reviewModel) {
		if !m.hasNote(noteID) {
			t.Fatal("note missing from the live model")
		}
	})
	// the read path answers through the model mapping
	notes, err := client.ListNotes(testCtx(), "", "")
	if err != nil || len(notes) != 1 {
		t.Fatalf("list notes = %d err %v", len(notes), err)
	}
	if notes[0].Body != "import is new" {
		t.Fatalf("note body = %q", notes[0].Body)
	}
}

func TestControlRejectsStaleEpochAfterReload(t *testing.T) {
	_, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	hand, _ := client.Handshake(testCtx())
	if err := client.Reload(testCtx(), session.ReloadCommand{}, hand.Epoch); err != nil {
		t.Fatalf("reload: %v", err)
	}
	_, err := client.AddNote(testCtx(), session.NoteHandle{File: "main.go", Side: "new", Start: 1, End: 1}, "late", "agent", hand.Epoch)
	if op, ok := session.AsOpError(err); !ok || op.Kind != session.ErrStaleEpoch {
		t.Fatalf("err = %v, want stale_epoch", err)
	}
}

func TestControlNavigateScrollsToFile(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	if _, err := client.Handshake(testCtx()); err != nil {
		t.Fatal(err)
	}
	if err := client.Navigate(testCtx(), session.NavigateTarget{File: "main.go", Hunk: 1}, 0); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	loop.Read(func(m *reviewModel) {
		if m.scroll == 0 {
			t.Fatal("navigate did not move the viewport")
		}
	})
	if err := client.Navigate(testCtx(), session.NavigateTarget{File: "missing.go"}, 0); err == nil {
		t.Fatal("navigate accepted an unknown file without a locator")
	}
}

func TestControlClearNotesRequiresConfirm(t *testing.T) {
	_, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	if _, err := client.Handshake(testCtx()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.AddNote(testCtx(), session.NoteHandle{File: "main.go", Start: 2}, "hello", "agent", 0); err != nil {
		t.Fatal(err)
	}
	data, err := client.ClearNotes(testCtx(), "", true, false, 0)
	if err != nil {
		t.Fatalf("clear without confirm: %v", err)
	}
	if confirmed, _ := data["confirmation_required"].(bool); !confirmed {
		t.Fatalf("missing confirmation flag: %+v", data)
	}
	rows, _ := service.st.FetchNotes("/repo", "diff", nil, nil)
	if len(rows) != 1 {
		t.Fatalf("unconfirmed clear removed notes: %d", len(rows))
	}
	data, err = client.ClearNotes(testCtx(), "", true, true, 0)
	if err != nil {
		t.Fatalf("clear with confirm: %v", err)
	}
	if removed, _ := data["removed"].(float64); removed != 1 && int(removed) != 1 {
		t.Fatalf("removed = %+v", data)
	}
	rows, _ = service.st.FetchNotes("/repo", "diff", nil, nil)
	if len(rows) != 0 {
		t.Fatalf("confirmed clear left %d rows", len(rows))
	}
}

func TestControlBindingMessageReachesFooter(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	if _, err := client.Handshake(testCtx()); err != nil {
		t.Fatal(err)
	}
	// binding updates ride the same channel the TUI loop consumes; the
	// inline loop applies them synchronously, so give the goroutine a beat.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		bound, writer := false, false
		loop.Read(func(m *reviewModel) {
			bound, writer = m.agentBound, m.agentWriter
		})
		if bound && writer {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("footer never learned about the binding")
}

func TestMarkPaintAddsInlineBackground(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	if _, err := client.Handshake(testCtx()); err != nil {
		t.Fatal(err)
	}
	var target int
	loop.Read(func(m *reviewModel) {
		line, ok := m.fileByPath("main.go")
		if !ok {
			t.Fatal("fixture file missing")
		}
		for index := line.start; index < line.end; index++ {
			if m.lineNumbers[index].new == 2 {
				target = index
			}
		}
	})
	mark := session.MarkRange{File: "main.go", Side: "new", Line: 2, Start: 0, End: 3, Tone: "info"}
	if _, err := client.AddMark(testCtx(), mark, 0); err != nil {
		t.Fatalf("add mark: %v", err)
	}
	loop.Read(func(m *reviewModel) {
		rendered := m.renderDiffLine(target, m.lines[target], m.styleForDiffLine(m.lines[target])).String()
		if !containsSGR(rendered) {
			t.Fatalf("mark did not paint an inline background: %q", rendered)
		}
	})
}

func containsSGR(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == 0x1b && s[i+1] == '[' {
			return true
		}
	}
	return false
}

func testCtx() context.Context { return context.Background() }

func TestConnectAgentModalSendsBindRequest(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	loop.Write(func(m *reviewModel) { m.sessionID = service.Row().ID })
	if err := service.st.UpsertBridge(store.BridgeRow{
		ID: "b-1", PID: 919, CWD: "/anywhere", Author: "claude",
		StartedAt: now, SeenAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	loop.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	open := false
	loop.Read(func(m *reviewModel) { open = m.connectAgent })
	if !open {
		var notice string
		loop.Read(func(m *reviewModel) { notice = m.notice })
		t.Fatalf("modal did not open: notice=%q", notice)
	}
	loop.Send(tea.KeyMsg{Type: tea.KeyEnter})
	req, err := service.st.FetchBindRequest("b-1")
	if err != nil || req.SessionID != service.Row().ID {
		t.Fatalf("bind request = %+v err %v", req, err)
	}
	loop.Read(func(m *reviewModel) {
		if m.connectAgent {
			t.Fatal("modal stayed open after connect")
		}
		if !strings.Contains(m.notice, "Connect request sent") {
			t.Fatalf("notice = %q", m.notice)
		}
	})
}

func TestConnectAgentEmptyListNotices(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	loop.Write(func(m *reviewModel) { m.sessionID = service.Row().ID })
	loop.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	loop.Read(func(m *reviewModel) {
		if m.connectAgent {
			t.Fatal("modal opened with no live bridges")
		}
		if !strings.Contains(m.notice, "No live agents") {
			t.Fatalf("notice = %q", m.notice)
		}
	})
}

func TestConnectPickerDisconnectsBoundBridge(t *testing.T) {
	loop, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	loop.Write(func(m *reviewModel) { m.sessionID = service.Row().ID })
	if err := service.st.UpsertBridge(store.BridgeRow{ID: "b-1", PID: 5, CWD: "/x",
		Author: "crush", Harness: "crush", BoundTo: service.Row().ID,
		StartedAt: now, SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	loop.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	loop.Send(tea.KeyMsg{Type: tea.KeyEnter})
	// disconnect is enforced directly: the session severs the bridge and the
	// presence row no longer claims a binding, with no stored request
	rows, err := service.st.FetchLiveBridges(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].BoundTo != "" {
		t.Fatalf("bridge still claims the session: %+v", rows)
	}
	loop.Read(func(m *reviewModel) {
		if !strings.Contains(m.notice, "Disconnected crush") {
			t.Fatalf("notice = %q", m.notice)
		}
	})
}

func TestSessionShutdownClearsBridgePresence(t *testing.T) {
	_, service, srv := newSessionFixture(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := service.st.UpsertBridge(store.BridgeRow{ID: "b-1", PID: 5, CWD: "/x",
		Author: "crush", Harness: "crush", BoundTo: service.Row().ID,
		StartedAt: now, SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := service.st.PutBindRequest(store.BindRequest{BridgeID: "b-2",
		SessionID: service.Row().ID, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	service.shutdown(srv)
	rows, err := service.st.FetchLiveBridges(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].BoundTo != "" {
		t.Fatalf("closed review left bridge bindings: %+v", rows)
	}
	if _, err := service.st.FetchBindRequest("b-2"); err == nil {
		t.Fatal("closed review left a pending connect request")
	}
}

func TestNoteEventsCarryActions(t *testing.T) {
	_, service, srv := newSessionFixture(t)
	defer service.shutdown(srv)
	events := make(chan session.Event, 16)
	client := session.NewClient(service.Row().Socket, 777)
	defer client.Close()
	if _, err := client.Handshake(testCtx()); err != nil {
		t.Fatal(err)
	}
	// attach a capture stream through the server hub
	go func() {
		stream, err := client.Events(testCtx())
		if err != nil {
			return
		}
		for event := range stream {
			events <- event
		}
	}()
	time.Sleep(100 * time.Millisecond)
	data, err := client.AddNote(testCtx(), session.NoteHandle{File: "main.go", Side: "new", Start: 2, End: 2}, "wake me", "user", 0)
	if err != nil {
		t.Fatal(err)
	}
	noteID, _ := data["note_id"].(string)
	if event := waitAction(t, events); event.Data["action"] != "added" {
		t.Fatalf("add event action = %q", event.Data["action"])
	}
	if err := client.RemoveNote(testCtx(), noteID, 0); err != nil {
		t.Fatal(err)
	}
	if event := waitAction(t, events); event.Data["action"] != "removed" {
		t.Fatalf("remove event action = %q", event.Data["action"])
	}
	// drain stragglers so the WAL can settle before TempDir removal
	for drain := true; drain; {
		select {
		case <-events:
		default:
			drain = false
		}
	}
	time.Sleep(100 * time.Millisecond)
}

func waitAction(t *testing.T, events chan session.Event) session.Event {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event.Kind == session.EventNoteChanged {
				return event
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no note event received")
		}
	}
}
