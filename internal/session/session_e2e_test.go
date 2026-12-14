package session

import (
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/testkit"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// stubController is a scriptable in-memory session for protocol tests.
type stubController struct {
	mu       sync.Mutex
	row      store.SessionRow
	epoch    int
	writer   int
	notes    []NoteView
	addErr   error
	reloaded []ReloadCommand
	marked   []MarkRange
	chatted  []string
}

func newStub(socket string) *stubController {
	return &stubController{row: store.SessionRow{
		ID: "sess-1", RepoRoot: "/repo", SessionPath: "/repo", PID: 999,
		Socket: socket, Build: Build, State: store.StateActive,
	}}
}

func (c *stubController) Context() (map[string]any, error) {
	return map[string]any{"file_count": 2, "epoch": c.CurrentEpoch()}, nil
}

func (c *stubController) Export(includePatch, includeNotes bool) (map[string]any, error) {
	out := map[string]any{"files": []map[string]any{{"path": "a.go"}}}
	if includePatch {
		out["patch"] = "PATCH"
	}
	if includeNotes {
		out["notes"] = c.noteList()
	}
	return out, nil
}

func (c *stubController) Navigate(target NavigateTarget) error { return nil }

func (c *stubController) Reload(command ReloadCommand) error {
	c.mu.Lock()
	c.reloaded = append(c.reloaded, command)
	c.epoch++
	c.row.Epoch = c.epoch
	c.mu.Unlock()
	return nil
}

func (c *stubController) AddNote(handle NoteHandle, body, author string) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.addErr != nil {
		return nil, c.addErr
	}
	id := "note-" + itoa(len(c.notes)+1)
	c.notes = append(c.notes, NoteView{ID: id, File: handle.File, Author: author, Body: body})
	return map[string]any{"note_id": id}, nil
}

func (c *stubController) ApplyNotes(items json.RawMessage) error { return nil }

func (c *stubController) noteList() []NoteView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]NoteView{}, c.notes...)
}

func (c *stubController) ListNotes(author, file string) ([]NoteView, error) {
	return c.noteList(), nil
}

func (c *stubController) RemoveNote(id string) error { return nil }

func (c *stubController) ClearNotes(file string, includeUser, confirm bool) (map[string]any, error) {
	return map[string]any{"removed": 0}, nil
}

func (c *stubController) AddMark(mark MarkRange) (map[string]any, error) {
	c.mu.Lock()
	c.marked = append(c.marked, mark)
	c.mu.Unlock()
	return map[string]any{"mark_id": "mark-1"}, nil
}

func (c *stubController) ClearMarks(file string) (map[string]any, error) {
	return map[string]any{"removed": 0}, nil
}

func (c *stubController) PostChat(text, author string) error {
	c.mu.Lock()
	c.chatted = append(c.chatted, text)
	c.mu.Unlock()
	return nil
}

func (c *stubController) CurrentEpoch() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch
}

func (c *stubController) Row() store.SessionRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.row
}

func (c *stubController) SetWriter(pid int) {
	c.mu.Lock()
	c.writer = pid
	c.mu.Unlock()
}

func itoa(v int) string { return string(rune('0' + v)) }

func startStub(t *testing.T) (*Server, *stubController, *eventHub) {
	t.Helper()
	c := newStub(testkit.SocketPath(t, "sess.sock"))
	var bindingCalls []Binding
	var bmu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		bmu.Lock()
		bindingCalls = append(bindingCalls, b)
		bmu.Unlock()
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	go srv.Serve()
	t.Cleanup(srv.Close)
	return srv, c, srv.hub
}

func clientFor(socket string, pid int) *Client {
	return NewClient(socket, pid)
}

func TestHandshakeGrantsWriterToFirstBinder(t *testing.T) {
	_, c, _ := startStub(t)
	first := clientFor(c.Row().Socket, 100)
	defer first.Close()
	hand, err := first.Handshake(context.Background())
	if err != nil {
		t.Fatalf("first handshake: %v", err)
	}
	if hand.Role != "writer" {
		t.Fatalf("first role = %q, want writer", hand.Role)
	}
	second := clientFor(c.Row().Socket, 200)
	defer second.Close()
	hand2, err := second.Handshake(context.Background())
	if err != nil {
		t.Fatalf("second handshake: %v", err)
	}
	if hand2.Role != "reader" || hand2.HolderPID != 100 {
		t.Fatalf("second bind = role %q holder %d, want reader/100", hand2.Role, hand2.HolderPID)
	}
}

func TestReaderMutationRefusedAndEpochStaleRejected(t *testing.T) {
	_, c, _ := startStub(t)
	writer := clientFor(c.Row().Socket, 100)
	defer writer.Close()
	if _, err := writer.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader := clientFor(c.Row().Socket, 200)
	defer reader.Close()
	if _, err := reader.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := reader.AddNote(context.Background(), NoteHandle{File: "a.go", Side: "new", Start: 1, End: 2}, "body", "agent", 0)
	op, ok := AsOpError(err)
	if !ok || op.Kind != ErrClaimHeld {
		t.Fatalf("reader write err = %v, want claim_held", err)
	}
	if _, err := writer.AddNote(context.Background(), NoteHandle{File: "a.go", Side: "new", Start: 1, End: 2}, "body", "agent", 999); err == nil {
		t.Fatal("stale epoch write accepted")
	} else if op, ok := AsOpError(err); !ok || op.Kind != ErrStaleEpoch {
		t.Fatalf("stale err = %v, want stale_epoch", err)
	}
}

func TestBuildMismatchRejectsWrites(t *testing.T) {
	_, c, _ := startStub(t)
	client := clientFor(c.Row().Socket, 100)
	defer client.Close()
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	client.Build = "older-build"
	if _, err := client.Context(context.Background()); err != nil {
		t.Fatalf("read allowed from mismatched build: %v", err)
	}
	err := client.PostChat(context.Background(), "hello", "agent", 0)
	if op, ok := AsOpError(err); !ok || op.Kind != ErrBuildMismatch {
		t.Fatalf("write err = %v, want build_mismatch", err)
	}
}

func TestWriterSlotReleasedWhenHolderGone(t *testing.T) {
	_, c, _ := startStub(t)
	first := clientFor(c.Row().Socket, 100)
	if _, err := first.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	first.Close()
	// the closed socket must free the slot; polling tolerates GC timing
	deadline := time.Now().Add(2 * time.Second)
	var second *Client
	for time.Now().Before(deadline) {
		second = clientFor(c.Row().Socket, 200)
		hand, err := second.Handshake(context.Background())
		if err == nil && hand.Role == "writer" {
			defer second.Close()
			return
		}
		second.Close()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("slot never released to second binder")
}

func TestEventsStreamCarriesPublishedNotes(t *testing.T) {
	srv, c, _ := startStub(t)
	client := clientFor(c.Row().Socket, 100)
	defer client.Close()
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := client.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	srv.Publish(Event{Kind: EventNoteChanged, NoteID: "note-1", File: "a.go", Epoch: 3,
		Data: map[string]string{"author": "user", "body": "fix this"}})
	select {
	case event := <-events:
		if event.Kind != EventNoteChanged || event.NoteID != "note-1" || event.Data["body"] != "fix this" {
			t.Fatalf("event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event received")
	}
}

func TestEnvelopeEchoesRequestID(t *testing.T) {
	_, c, _ := startStub(t)
	client := clientFor(c.Row().Socket, 100)
	defer client.Close()
	req, err := client.request(context.Background(), "GET", "/v1/session", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env Envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatal(err)
	}
	if env.RequestID == "" {
		t.Fatal("request id not echoed")
	}
}

func TestReloadBumpsEpoch(t *testing.T) {
	_, c, _ := startStub(t)
	client := clientFor(c.Row().Socket, 100)
	defer client.Close()
	hand, err := client.Handshake(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := hand.Epoch
	if err := client.Reload(context.Background(), ReloadCommand{}, before); err != nil {
		t.Fatal(err)
	}
	if client.Epoch() <= before {
		t.Fatalf("epoch %d did not advance past %d", client.Epoch(), before)
	}
}

func TestHandshakeCarriesHarnessIntoBinding(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "h.sock"))
	var last Binding
	var mu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		mu.Lock()
		last = b
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	client := clientFor(c.Row().Socket, 321)
	defer client.Close()
	client.Harness = "crush"
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		b := last
		mu.Unlock()
		if b.Bound && b.Writer && b.Harness == "crush" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := last
	mu.Unlock()
	t.Fatalf("binding never reported harness crush: %+v", got)
}

func TestReaderHarnessSurvivesWriter(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "surv.sock"))
	var last Binding
	var mu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		mu.Lock()
		last = b
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	writer := clientFor(c.Row().Socket, 400)
	writer.Harness = "crush"
	if _, err := writer.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader := clientFor(c.Row().Socket, 401)
	reader.Harness = "claude-code"
	if _, err := reader.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		b := last
		mu.Unlock()
		if b.Bound && !b.Writer && b.Harness == "claude-code" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	got := last
	mu.Unlock()
	t.Fatalf("chip lost the remaining harness: %+v", got)
}

func TestRehandshakeUpgradesHarness(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "up.sock"))
	var last Binding
	var mu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		mu.Lock()
		last = b
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	client := clientFor(c.Row().Socket, 500)
	defer client.Close()
	client.Harness = "agent"
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	client.Harness = "crush"
	if hand, err := client.Handshake(context.Background()); err != nil || hand.Role != "writer" {
		t.Fatalf("re-handshake: %+v err %v", hand, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		b := last
		mu.Unlock()
		if b.Writer && b.Harness == "crush" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	got := last
	mu.Unlock()
	t.Fatalf("binding never upgraded: %+v", got)
}

func TestClientCloseReleasesBindingPromptly(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "rel.sock"))
	var last Binding
	var mu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		mu.Lock()
		last = b
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	client := clientFor(c.Row().Socket, 600)
	client.Harness = "crush"
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, err := client.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for range events {
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		b := last
		mu.Unlock()
		if b.Bound && b.Writer {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Closing must tear down the streaming subscription too: while that
	// connection stayed open the session kept reporting the bridge bound.
	client.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		b := last
		mu.Unlock()
		if !b.Bound {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := last
	mu.Unlock()
	t.Fatalf("binding stayed lit after client close: %+v", got)
}

func TestWriterReleasedReachesSubscriber(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "wr.sock"))
	srv, err := NewServer(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	writer := clientFor(c.Row().Socket, 700)
	writer.Harness = "crush"
	if _, err := writer.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	reader := clientFor(c.Row().Socket, 701)
	reader.Harness = "claude-code"
	if hand, err := reader.Handshake(context.Background()); err != nil || hand.Role != "reader" {
		t.Fatalf("reader handshake: %+v err %v", hand, err)
	}
	events, err := reader.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case event, open := <-events:
			if !open {
				t.Fatal("reader stream closed instead of delivering")
			}
			if event.Kind == EventWriterReleased {
				return
			}
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Fatal("writer_released never reached the reader")
}
