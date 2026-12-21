package bridge

import (
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/testkit"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

func seedBridgeStore(t *testing.T, repo string) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// liveSocket stands in for a bound session's control socket.
func liveSocket(t *testing.T) string {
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

func seedSessionRow(t *testing.T, st *store.Store, socket string) {
	t.Helper()
	err := st.UpsertSession(store.SessionRow{
		ID: "sess-live", RepoRoot: "/repo", SessionPath: "/repo", PID: 42,
		Socket: socket, Build: session.Build, State: store.StateActive, Epoch: 2,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func newTestBridge(t *testing.T) *Bridge {
	t.Helper()
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: st.Path()})
	return b
}

func noteRow(id, author, body, createdAt string) store.NoteRow {
	return store.NoteRow{
		ID: id, RepoRoot: "/repo", DiffKey: "diff", Author: author,
		Classification: store.ClassLocal, FilePath: "a.go", Side: store.SideNew,
		StartLine: 2, EndLine: 2, Body: body, CreatedAt: createdAt,
	}
}

func TestWakeFiltersOwnAuthorAndReplies(t *testing.T) {
	b := newTestBridge(t)
	human := noteRow("n1", "user", "fix this", "2026-01-01T10:00:00Z")
	reply := noteRow("n2", "user", "reply body", "2026-01-01T10:01:00Z")
	reply.ReplyTo = "n1"
	own := noteRow("n3", "claude", "agent note", "2026-01-01T10:02:00Z")

	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: human.ID, File: "a.go", Epoch: 4,
		Data: map[string]string{"author": "user", "body": human.Body, "created_at": human.CreatedAt}})
	if got := len(b.PendingWakes()); got != 1 {
		t.Fatalf("human note did not queue: %d", got)
	}
	if b.DeliveredCount() != 1 {
		t.Fatalf("delivered ledger = %d", b.DeliveredCount())
	}
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: reply.ID, Data: map[string]string{"author": "user", "reply_to": "n1"}})
	if got := len(b.PendingWakes()); got != 0 {
		t.Fatalf("reply queued as a wake: %d", got)
	}
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: own.ID, Data: map[string]string{"author": "claude"}})
	if got := len(b.PendingWakes()); got != 0 {
		t.Fatalf("own author queued: %d", got)
	}
	// redelivery of the same note is suppressed
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: human.ID, Data: map[string]string{"author": "user"}})
	if got := len(b.PendingWakes()); got != 0 {
		t.Fatalf("duplicate wake queued: %d", got)
	}
}

func TestPollReturnsNewNotesAndDedupesWithPush(t *testing.T) {
	b := newTestBridge(t)
	cursor := time.Now().UTC().Format(time.RFC3339)
	if err := b.st.WriteNoteBatch([]store.NoteRow{noteRow("n1", "user", "before bind", cursor)}); err != nil {
		t.Fatal(err)
	}
	// bind sets the wake cursor at "now"; the pre-bind note must not wake
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("bind: %v", err)
	}
	fresh, err := b.PollNotes("")
	if err != nil || len(fresh) != 0 {
		t.Fatalf("pre-bind note leaked: %d err %v", len(fresh), err)
	}
	time.Sleep(1100 * time.Millisecond)
	after := time.Now().UTC().Format(time.RFC3339)
	if err := b.st.WriteNoteBatch([]store.NoteRow{noteRow("n2", "user", "after bind", after)}); err != nil {
		t.Fatal(err)
	}
	fresh, err = b.PollNotes("")
	if err != nil || len(fresh) != 1 || fresh[0].ID != "n2" {
		t.Fatalf("poll = %+v err %v", fresh, err)
	}
	again, err := b.PollNotes("")
	if err != nil || len(again) != 0 {
		t.Fatalf("poll repeated: %d", len(again))
	}
}

func TestPollRespectsExplicitCursor(t *testing.T) {
	b := newTestBridge(t)
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	old := "2000-01-01T00:00:00Z"
	if err := b.st.WriteNoteBatch([]store.NoteRow{noteRow("old-1", "user", "ancient", old)}); err != nil {
		t.Fatal(err)
	}
	fresh, err := b.PollNotes("")
	if err != nil || len(fresh) != 0 {
		t.Fatalf("bind cursor must exclude the ancient note: %+v", fresh)
	}
	older, err := b.PollNotes("1990-01-01T00:00:00Z")
	if err != nil || len(older) != 1 || older[0].ID != "old-1" {
		t.Fatalf("explicit older cursor = %+v", older)
	}
}

func TestRequeueWakeAfterFailedSend(t *testing.T) {
	b := newTestBridge(t)
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: "n1", Data: map[string]string{"author": "user", "body": "x"}})
	wakes := b.PendingWakes()
	if len(wakes) != 1 {
		t.Fatalf("wakes = %d", len(wakes))
	}
	b.RequeueWake(wakes[0])
	again := b.PendingWakes()
	if len(again) != 1 || again[0].ID != "n1" {
		t.Fatalf("requeued = %+v", again)
	}
}

func TestStatusReportsUnboundReason(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b := New(Options{RepoRoot: "/repo", StorePath: st.Path()})
	status := b.Status()
	if status.Bound {
		t.Fatal("bound without any live session")
	}
	if status.Reason == "" {
		t.Fatal("unbind reason missing")
	}
}

func TestWorkingDirectoryOutsideRepositoryStaysUnbound(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	b := New(Options{WorkingDir: os.TempDir(), StorePath: st.Path(), LogPath: filepath.Join(t.TempDir(), "log")})
	status := b.Status()
	if status.Bound || status.Reason == "" {
		t.Fatalf("status = %+v", status)
	}
}

func TestBindIsSilentByDefault(t *testing.T) {
	b := newTestBridge(t)
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if wakes := b.PendingWakes(); len(wakes) != 0 {
		t.Fatalf("silent bind produced wakes: %+v", wakes)
	}
}

func TestBindAnnouncementOptIn(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: st.Path(), Announce: true})
	b.onWake = func() {}
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wakes []session.NoteView
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if wakes = b.PendingWakes(); len(wakes) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(wakes) != 1 || wakes[0].ID != "session:sess-live" || wakes[0].Author != "chunk" {
		t.Fatalf("announcement = %+v", wakes)
	}
	if len(wakes[0].Files) != 2 || wakes[0].Files[0] != "main.go" || wakes[0].Files[1] != "util.go" {
		t.Fatalf("connect payload must carry every edited file: %+v", wakes[0].Files)
	}
	if !strings.Contains(wakes[0].Body, "main.go") || !strings.Contains(wakes[0].Body, "util.go") {
		t.Fatalf("body missing files: %q", wakes[0].Body)
	}
	// a rebind must not announce the same session twice
	b.mu.Lock()
	bound := b.client != nil
	b.mu.Unlock()
	if !bound {
		t.Fatal("not bound")
	}
	if again := b.PendingWakes(); len(again) != 0 {
		t.Fatalf("rebind re-announced: %+v", again)
	}
}

func TestBindAnnouncementSurvivesSessionRestart(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: st.Path(), Announce: true})
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	var drained []session.NoteView
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if drained = b.PendingWakes(); len(drained) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(drained) != 1 {
		t.Fatalf("wakes = %d", len(drained))
	}
	// session dies and a successor appears under a new id
	b.markUnbound()
	st = b.st
	if err := st.DeleteSession("sess-live"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertSession(store.SessionRow{
		ID: "sess-live-2", RepoRoot: "/repo", SessionPath: "/repo", PID: 43,
		Socket: liveSocket(t), Build: session.Build, State: store.StateActive, Epoch: 1,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	newStubSession(t, mustRow(t, st, "sess-live-2").Socket)
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	var wakes []session.NoteView
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if wakes = b.PendingWakes(); len(wakes) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(wakes) != 1 || wakes[0].ID != "session:sess-live-2" {
		t.Fatalf("successor announcement = %+v", wakes)
	}
}

func mustRow(t *testing.T, st *store.Store, id string) store.SessionRow {
	t.Helper()
	rows, err := st.FetchSessions("/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("row %s missing", id)
	return store.SessionRow{}
}

func TestBindsBySubtreeWhenWorkingDirOutsideRepository(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	if err := st.UpsertSession(store.SessionRow{
		ID: "sess-nested", RepoRoot: "/repo/nested", SessionPath: "/repo/nested", PID: 44,
		Socket: socket, Build: session.Build, State: store.StateActive, Epoch: 3,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	newStubSession(t, socket)
	// the agent host runs at /repo, which is not itself a git repository
	b := New(Options{WorkingDir: "/repo", Author: "claude", StorePath: st.Path()})
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("bind by subtree: %v", err)
	}
	status := b.Status()
	if !status.Bound || status.Session != "sess-nested" {
		t.Fatalf("status = %+v", status)
	}
}

func TestSubtreeMatchStaysAmbiguousWithTwoSessions(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	for _, id := range []string{"sess-a", "sess-b"} {
		socket := liveSocket(t)
		if err := st.UpsertSession(store.SessionRow{
			ID: id, RepoRoot: "/repo/" + id, SessionPath: "/repo/" + id, PID: 45,
			Socket: socket, Build: session.Build, State: store.StateActive, Epoch: 1,
			StartedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			t.Fatal(err)
		}
		newStubSession(t, socket)
	}
	b := New(Options{WorkingDir: "/repo", Author: "claude", StorePath: st.Path()})
	err := b.Bind(context.Background())
	if op, ok := session.AsOpError(err); !ok || op.Kind != session.ErrAmbiguous {
		t.Fatalf("err = %v, want ambiguous_session", err)
	}
}

func TestBindRequestPinsSessionAcrossDirectories(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	// bridge working directory shares no relationship with the session root
	b := New(Options{WorkingDir: "/nope/elsewhere", Author: "claude", StorePath: st.Path()})
	if err := b.Bind(context.Background()); err == nil {
		t.Fatal("bind succeeded without a directory relationship")
	}
	if err := st.PutBindRequest(store.BindRequest{BridgeID: b.id, SessionID: "sess-live",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if !b.ApplyBindRequest() {
		t.Fatal("bind request not consumed")
	}
	if _, err := st.FetchBindRequest(b.id); err == nil {
		t.Fatal("request survived consumption")
	}
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("pinned bind: %v", err)
	}
	if status := b.Status(); !status.Bound || status.Session != "sess-live" {
		t.Fatalf("status = %+v", status)
	}
}

func TestPresenceHeartbeatVisibleToTUI(t *testing.T) {
	b := newTestBridge(t)
	live, err := b.st.FetchLiveBridges(10 * time.Second)
	if err != nil || len(live) != 1 {
		t.Fatalf("presence rows = %+v err %v", live, err)
	}
	if live[0].Author != "claude" || live[0].PID != os.Getpid() {
		t.Fatalf("presence = %+v", live[0])
	}
	b.Close()
	live, _ = b.st.FetchLiveBridges(10 * time.Second)
	if len(live) != 0 {
		t.Fatalf("presence survived Close: %+v", live)
	}
}

func TestPresenceReflectsBindLifecycle(t *testing.T) {
	b := newTestBridge(t)
	live, err := b.st.FetchLiveBridges(10 * time.Second)
	if err != nil || len(live) != 1 || live[0].BoundTo != "" {
		t.Fatalf("fresh bridge should be waiting: %+v err %v", live, err)
	}
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	live, _ = b.st.FetchLiveBridges(10 * time.Second)
	if len(live) != 1 || live[0].BoundTo != "sess-live" {
		t.Fatalf("bound state missing from presence: %+v", live)
	}
	b.markUnbound()
	live, _ = b.st.FetchLiveBridges(10 * time.Second)
	if len(live) != 1 || live[0].BoundTo != "" {
		t.Fatalf("unbind state not cleared: %+v", live)
	}
}

func TestStoreFailureAtStartupRecoversAndRegisters(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// store path under a plain file cannot be created: startup open fails
	badPath := filepath.Join(blocker, "chunk.db")
	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: badPath,
		LogPath: filepath.Join(t.TempDir(), "log")})
	if b.Status().Bound {
		t.Fatal("bound without a store")
	}
	if b.hasPendingWakes() {
		t.Fatal("unexpected wakes")
	}
	// fix the path: the next ensure must open, heartbeat, and register
	bad := b.opts.StorePath
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(bad)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !b.ensureStore() {
		t.Fatal("ensureStore did not recover")
	}
	live, err := b.st.FetchLiveBridges(10 * time.Second)
	if err != nil || len(live) != 1 || live[0].Author != "claude" {
		t.Fatalf("presence after recovery = %+v err %v", live, err)
	}
}

func TestDatabaseWipedUnderBridgeReopens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chunk.db")
	socket := liveSocket(t)
	st, err := store.Open(path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	st.Close()

	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: path,
		LogPath: filepath.Join(dir, "log")})
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	// user wipes the whole state directory while the bridge runs
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.heartbeat() // detach detected → reopen
	if !b.ensureStore() {
		t.Fatal("store not reopened")
	}
	fresh, err := store.Open(path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	live, _ := fresh.FetchLiveBridges(30 * time.Second)
	if len(live) != 1 || live[0].BoundTo == "" {
		t.Fatalf("presence after reopen = %+v", live)
	}
	fresh.Close()
}

func TestRevokedBridgeHeldUntilUnblock(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	var mu sync.Mutex
	var last session.Binding
	_, srv := newStubSessionTracking(t, socket, func(u session.Binding) {
		mu.Lock()
		last = u
		mu.Unlock()
	})
	b := New(Options{RepoRoot: "/repo", Author: "agent", Harness: "crush", StorePath: st.Path()})
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor := func(what string, ok func(session.Binding) bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			got := last
			mu.Unlock()
			if ok(got) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		got := last
		mu.Unlock()
		t.Fatalf("session binding never reached %s: %+v", what, got)
	}
	waitFor("bound writer", func(x session.Binding) bool { return x.Bound && x.Writer })
	// the host disconnects outright: connections are cut and later handshakes
	// are refused, with no request round-trip through the store
	srv.Revoke(os.Getpid())
	waitFor("unbound", func(x session.Binding) bool { return !x.Bound })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := b.Status(); !s.Bound {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := b.Bind(context.Background()); err == nil {
		t.Fatalf("rebind succeeded while the review holds the bridge: status=%+v", b.Status())
	}
	if reason := b.Status().Reason; reason != "held by the review" {
		t.Fatalf("held reason = %q", reason)
	}
	srv.Unblock(os.Getpid())
	if err := b.Bind(context.Background()); err != nil {
		t.Fatalf("rebind after unblock: %v", err)
	}
	if s := b.Status(); !s.Bound || s.Session != "sess-live" {
		t.Fatalf("status = %+v", s)
	}
}

func TestReaderPromotesOnWriterReleased(t *testing.T) {
	b := newTestBridge(t)
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	// stand in for a bridge that bound while another held the writer slot
	b.mu.Lock()
	b.role = "reader"
	b.mu.Unlock()
	b.HandleEvent(session.Event{Kind: session.EventWriterReleased})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := b.Status(); st.Bound && st.Role == "writer" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("reader never promoted after writer release: %+v", b.Status())
}

func TestStatusCarriesHarness(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	b := New(Options{RepoRoot: "/repo", Author: "claude", Harness: "crush", StorePath: st.Path()})
	if status := b.Status(); status.Harness != "crush" {
		t.Fatalf("status harness = %q", status.Harness)
	}
	rows, _ := b.st.FetchLiveBridges(10 * time.Second)
	if len(rows) != 1 || rows[0].Harness != "crush" {
		t.Fatalf("presence harness = %+v", rows)
	}
}

func TestDeleteEventsNeverWake(t *testing.T) {
	b := newTestBridge(t)
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: "n1",
		Data: map[string]string{"author": "user", "action": "added", "body": "look here"}})
	if wakes := b.PendingWakes(); len(wakes) != 1 {
		t.Fatalf("added note did not queue: %+v", wakes)
	}
	// re-add is blocked by the ledger, then the deletion arrives
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: "n2",
		Data: map[string]string{"author": "user", "action": "added", "body": "delete me soon"}})
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: "n2",
		Data: map[string]string{"author": "user", "action": "removed"}})
	if wakes := b.PendingWakes(); len(wakes) != 0 {
		t.Fatalf("deleted note still queued: %+v", wakes)
	}
	// edits do not wake either
	b.HandleEvent(session.Event{Kind: session.EventNoteChanged, NoteID: "n3",
		Data: map[string]string{"author": "user", "action": "edited", "body": "amended"}})
	if wakes := b.PendingWakes(); len(wakes) != 0 {
		t.Fatalf("edited note woke: %+v", wakes)
	}
}

func TestInitializeIdentifiesHarness(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	newStubSession(t, socket)
	b := New(Options{RepoRoot: "/repo", Author: "claude", StorePath: st.Path()})
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	// the host declares itself during MCP initialize
	b.NoteHarness("crush")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ := b.st.FetchLiveBridges(10 * time.Second)
		if len(rows) == 1 && rows[0].Harness == "crush" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	rows, _ := b.st.FetchLiveBridges(10 * time.Second)
	t.Fatalf("presence not upgraded: %+v", rows)
}

func TestWakeContentCarriesReplyPath(t *testing.T) {
	note := session.NoteView{ID: "note-7", Author: "user", Body: "is this accurate?",
		File: "README.md", Side: "new", Start: 9, EndLine: 13, Epoch: 2}
	content := wakeContent(note)
	if !strings.Contains(content, "is this accurate?") ||
		!strings.Contains(content, `reply_to="note-7"`) ||
		!strings.Contains(content, "post_chat") {
		t.Fatalf("wake content lost the reply path: %q", content)
	}
	announce := wakeContent(session.NoteView{ID: "session:abc", Author: "chunk", Body: "chunk review connected"})
	if !strings.Contains(announce, "add_note") || !strings.Contains(announce, "post_chat") ||
		strings.Contains(announce, `reply_to="session:abc"`) {
		t.Fatalf("bind announce reply path wrong: %q", announce)
	}
}

func TestPollToolDescriptionNamesReplyPath(t *testing.T) {
	tools := NewTools(newTestBridge(t))
	cl, err := client.NewInProcessClient(tools.server.MCP())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var initReq mcpgo.InitializeRequest
	initReq.Params.ClientInfo = mcpgo.Implementation{Name: "crush", Version: "test"}
	if _, err := cl.Initialize(ctx, initReq); err != nil {
		t.Fatal(err)
	}
	listed, err := cl.ListTools(ctx, mcpgo.ListToolsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "poll_comments" {
			continue
		}
		if !strings.Contains(tool.Description, "reply_to") {
			t.Fatalf("poll description lost the reply path: %q", tool.Description)
		}
		return
	}
	t.Fatal("poll_comments not registered")
}

func TestIdentifyRacingBindUpgradesSession(t *testing.T) {
	st := seedBridgeStore(t, "/repo")
	socket := liveSocket(t)
	seedSessionRow(t, st, socket)
	var mu sync.Mutex
	upgraded := false
	newStubSessionTracking(t, socket, func(u session.Binding) {
		if u.Bound && u.Writer && u.Harness == "crush" {
			mu.Lock()
			upgraded = true
			mu.Unlock()
		}
	})
	b := New(Options{RepoRoot: "/repo", Author: "agent", Harness: "placeholder", StorePath: st.Path()})
	// The host identifies itself in the window between the bind handshake
	// returning and the client being published: the same-directory
	// auto-connect race. The identification must still reach the session.
	b.bindProbe = func() { b.NoteHarness("crush") }
	if err := b.Bind(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := upgraded
		mu.Unlock()
		if done {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("session never saw the harness identified during bind")
}

func TestDetectHarnessFromCrushEnvironment(t *testing.T) {
	for _, key := range []string{"CRUSH_VERSION", "CRUSH", "AI_AGENT", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"} {
		t.Setenv(key, "")
	}
	t.Setenv("CRUSH", "1")
	if got := DetectHarness(); got != "crush" {
		t.Fatalf("DetectHarness with CRUSH=1 = %q", got)
	}
	t.Setenv("CRUSH", "")
	t.Setenv("AI_AGENT", "crush")
	if got := DetectHarness(); got != "crush" {
		t.Fatalf("DetectHarness with AI_AGENT=crush = %q", got)
	}
	t.Setenv("AI_AGENT", "")
	if got := DetectHarness(); got != "" {
		t.Fatalf("DetectHarness with no host markers = %q", got)
	}
}

func TestExplicitHarnessWinsOverInitialize(t *testing.T) {
	b := newTestBridge(t)
	b.NoteHarness("crush")
	b.mu.Lock()
	b.opts.HarnessExplicit = true
	b.opts.Harness = "myhost"
	b.mu.Unlock()
	b.NoteHarness("crush")
	if got := b.Status().Harness; got != "myhost" {
		t.Fatalf("initialize overrode explicit harness: %q", got)
	}
}
