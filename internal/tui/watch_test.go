package tui

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
)

func watchStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// step runs one message through the live model, as the Bubble Tea loop would.
func step(t *testing.T, m *reviewModel, message tea.Msg) *reviewModel {
	t.Helper()
	updated, _ := m.Update(message)
	next := updated.(reviewModel)
	return &next
}

// beat runs one heartbeat and returns the scheduled follow-up command.
func beat(t *testing.T, m *reviewModel) (*reviewModel, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(liveTickMsg{})
	next := updated.(reviewModel)
	return &next, cmd
}

func seedWaitingBridge(t *testing.T, st *store.Store, id, cwd string, pid int, started time.Time) {
	t.Helper()
	if err := st.UpsertBridge(store.BridgeRow{ID: id, PID: pid, CWD: cwd,
		Author: "agent", Harness: "crush", StartedAt: started.Format(time.RFC3339Nano),
		SeenAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
}

func pairingModel(st *store.Store) *reviewModel {
	m := newReviewModel([]byte(notePatch), false)
	m.store = st
	m.sessionID = "sess-1"
	m.sessionRepo = "/repo"
	m.autoConnect = true
	return &m
}

// watchingModel is a live review with the reload pass on and no store, so only
// the source watch is exercised.
func watchingModel() *reviewModel {
	m := newReviewModel([]byte(notePatch), false)
	m.autoRefresh = true
	m.liveEvery = time.Millisecond
	return &m
}

func pendingSession(t *testing.T, st *store.Store, bridgeID string) string {
	t.Helper()
	req, err := st.FetchBindRequest(bridgeID)
	if err != nil {
		return ""
	}
	return req.SessionID
}

func TestAutoPairQueuesWaitingBridgeInSameRepository(t *testing.T) {
	st := watchStore(t)
	now := time.Now().UTC()
	seedWaitingBridge(t, st, "older", "/repo", 11, now.Add(-2*time.Minute))
	seedWaitingBridge(t, st, "newest", "/repo/internal", 12, now.Add(-time.Minute))
	if err := st.UpsertBridge(store.BridgeRow{ID: "elsewhere", PID: 13, CWD: "/repo",
		Author: "agent", Harness: "claude-code", BoundTo: "sess-2",
		StartedAt: now.Format(time.RFC3339Nano), SeenAt: now.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	seedWaitingBridge(t, st, "outside", "/other", 14, now.Add(-time.Second))

	model := pairingModel(st)
	model, _ = beat(t, model)

	if got := pendingSession(t, st, "newest"); got != "sess-1" {
		t.Fatalf("newest in-repo bridge was not paired: %q", got)
	}
	if got := pendingSession(t, st, "older"); got != "" {
		t.Fatalf("older bridge queued over the newest: %q", got)
	}
	if got := pendingSession(t, st, "elsewhere"); got != "" {
		t.Fatalf("bridge bound to another session was claimed: %q", got)
	}
	if got := pendingSession(t, st, "outside"); got != "" {
		t.Fatalf("bridge outside the repository was paired: %q", got)
	}
}

func TestAutoPairStopsOnceABridgeIsConnected(t *testing.T) {
	st := watchStore(t)
	seedWaitingBridge(t, st, "waiting", "/repo", 21, time.Now().UTC())
	model := pairingModel(st)
	model.agentBound, model.agentWriter = true, true
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "waiting"); got != "" {
		t.Fatalf("pairing ran while a bridge was connected: %q", got)
	}
}

func TestAutoPairRespectsExplicitDisconnect(t *testing.T) {
	st := watchStore(t)
	seedWaitingBridge(t, st, "cut", "/repo", 31, time.Now().UTC())
	model := pairingModel(st)
	model.bridges = []store.BridgeRow{{ID: "cut", PID: 31, CWD: "/repo", BoundTo: "sess-1"}}
	model.bridgePick = 0
	var mu sync.Mutex
	revoked := 0
	model.revokeBridge = func(pid int) {
		mu.Lock()
		revoked++
		mu.Unlock()
	}
	model.sendToggleRequest()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := revoked >= 1
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	count := revoked
	mu.Unlock()
	if count != 1 {
		t.Fatalf("disconnect did not revoke the bridge: %d", count)
	}
	if got := pendingSession(t, st, "cut"); got != "" {
		t.Fatalf("disconnect queued a bind request: %q", got)
	}
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "cut"); got != "" {
		t.Fatalf("auto-pair undid the explicit disconnect: %q", got)
	}
}

func TestAutoPairCapsAttemptsPerBridgeIncarnation(t *testing.T) {
	st := watchStore(t)
	started := time.Now().UTC().Add(-time.Minute)
	seedWaitingBridge(t, st, "deaf", "/repo", 41, started)
	model := pairingModel(st)
	for round := 1; round <= maxPairAttempts; round++ {
		model, _ = beat(t, model)
		if got := pendingSession(t, st, "deaf"); got != "sess-1" {
			t.Fatalf("attempt %d did not queue a request: %q", round, got)
		}
		// the bridge consumes the request but never binds
		if err := st.DeleteBindRequest("deaf"); err != nil {
			t.Fatal(err)
		}
	}
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "deaf"); got != "" {
		t.Fatalf("pairing kept hammering a deaf bridge: %q", got)
	}
	// a restarted bridge registers a fresh presence row, so pairing resumes
	seedWaitingBridge(t, st, "deaf-2", "/repo", 42, time.Now().UTC())
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "deaf-2"); got != "sess-1" {
		t.Fatalf("restarted bridge was not retried: %q", got)
	}
}

func TestAutoPairSkippedWhilePickerOpen(t *testing.T) {
	st := watchStore(t)
	seedWaitingBridge(t, st, "waiting", "/repo", 51, time.Now().UTC())
	model := pairingModel(st)
	model.connectAgent = true
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "waiting"); got != "" {
		t.Fatalf("pairing ran while the picker was open: %q", got)
	}
}

func TestPairingDisabledLeavesBridgeWaiting(t *testing.T) {
	st := watchStore(t)
	seedWaitingBridge(t, st, "waiting", "/repo", 61, time.Now().UTC())
	model := pairingModel(st)
	model.autoConnect = false
	model, _ = beat(t, model)
	if got := pendingSession(t, st, "waiting"); got != "" {
		t.Fatalf("disabled pairing still queued a request: %q", got)
	}
}

func TestAutoRefreshAppliesChangedSource(t *testing.T) {
	model := watchingModel()
	var synced []int
	model.epochSync = func(epoch int) { synced = append(synced, epoch) }
	var events []session.Event
	model.eventSink = func(event session.Event) { events = append(events, event) }
	model.reload = func() ([]byte, error) { return []byte(notePatch + "extra\n"), nil }

	model, cmd := beat(t, model)
	if cmd == nil {
		t.Fatal("a reloadable source must schedule a read")
	}
	message, ok := cmd().(liveReadMsg)
	if !ok {
		t.Fatalf("the heartbeat scheduled %T, want a source read", message)
	}
	model = step(t, model, message)

	if len(model.lines) == 0 || model.lines[len(model.lines)-1] != "extra" {
		t.Fatalf("changed source not applied: %v", model.lines)
	}
	if model.epoch != 1 {
		t.Fatalf("epoch = %d, want 1", model.epoch)
	}
	if len(synced) != 1 || synced[0] != 1 {
		t.Fatalf("reload did not sync the session epoch: %v", synced)
	}
	if len(events) != 1 || events[0].Kind != session.EventContentReloaded {
		t.Fatalf("events = %+v, want one content reload", events)
	}
}

func TestAutoRefreshIgnoresUnchangedSource(t *testing.T) {
	model := watchingModel()
	model.reload = func() ([]byte, error) { return []byte(notePatch), nil }

	model, cmd := beat(t, model)
	model = step(t, model, cmd())
	if model.epoch != 0 {
		t.Fatalf("unchanged source bumped the epoch to %d", model.epoch)
	}
	if len(model.lines) == 0 || model.lines[len(model.lines)-1] == "extra" {
		t.Fatalf("unchanged source changed the review: %v", model.lines)
	}
}

func TestAutoRefreshDeferredWhileComposing(t *testing.T) {
	model := watchingModel()
	model.composerActive = true
	model.noteDraft = "half a thought"
	model.reload = func() ([]byte, error) { return []byte(notePatch + "extra\n"), nil }

	model, cmd := beat(t, model)
	if cmd == nil {
		t.Fatal("the heartbeat must keep running while a reload is deferred")
	}
	if _, isRead := cmd().(liveReadMsg); isRead {
		t.Fatal("a source read started while the user was composing")
	}
	if model.noteDraft != "half a thought" || model.epoch != 0 {
		t.Fatalf("deferred reload disturbed the review: draft=%q epoch=%d", model.noteDraft, model.epoch)
	}
}

func TestAutoRefreshDiscardsReadSupersededByExplicitReload(t *testing.T) {
	model := watchingModel()
	round := 0
	model.reload = func() ([]byte, error) {
		round++
		if round == 1 {
			return []byte(notePatch), nil
		}
		return []byte(notePatch + "explicit\n"), nil
	}

	model, cmd := beat(t, model)
	stale, ok := cmd().(liveReadMsg)
	if !ok {
		t.Fatalf("the heartbeat scheduled %T, want a source read", stale)
	}
	// an explicit r reload lands while the automatic read is in flight
	model.refresh()
	model = step(t, model, stale)
	if model.lines[len(model.lines)-1] != "explicit" {
		t.Fatalf("stale read replaced the explicit reload: %v", model.lines)
	}
}

func TestAutoRefreshReportsEachFailureReasonOnce(t *testing.T) {
	model := watchingModel()
	model.reload = func() ([]byte, error) { return nil, store.ErrBusyTimeout }

	model, cmd := beat(t, model)
	model = step(t, model, cmd())
	if model.notice == "" {
		t.Fatal("the first failure was not reported")
	}
	// the notice is consumed by input; the same failure stays quiet afterwards
	model.notice = ""
	model, cmd = beat(t, model)
	model = step(t, model, cmd())
	if model.notice != "" {
		t.Fatalf("the same failure was reported again: %q", model.notice)
	}
	if model.patch != notePatch || model.epoch != 0 {
		t.Fatalf("a failed read altered the review: epoch=%d", model.epoch)
	}
}

func TestAutoRefreshKeepsCompatibleNotes(t *testing.T) {
	st := watchStore(t)
	model := watchingModel()
	model.attachNotes(st, "/repo/y", "diff")
	model.selectionStart, model.selectionEnd, model.selectionActive = 5, 5, true
	model.noteDraft = "anchored on -old"
	model.saveNote()
	model.selectionActive = false

	// the same anchored line, with unrelated context added below it
	grown := strings.Replace(notePatch, "+new2\n", "+new2\n+new3\n", 1)
	model.reload = func() ([]byte, error) { return []byte(grown), nil }

	model, cmd := beat(t, model)
	model = step(t, model, cmd())

	if len(model.notes) != 1 {
		t.Fatalf("auto-refresh dropped a compatible note: %+v", model.notes)
	}
	if model.epoch != 1 {
		t.Fatalf("epoch = %d, want 1", model.epoch)
	}
	if !strings.Contains(model.patch, "+new3") {
		t.Fatalf("auto-refresh did not install the new content: %q", model.patch)
	}
}

func TestPlainModelsNeverArmTheHeartbeat(t *testing.T) {
	model := newReviewModel([]byte(notePatch), false)
	if model.Init() != nil {
		t.Fatal("a model without a live session must not schedule ticks")
	}
	model.autoRefresh = true
	if model.Init() == nil {
		t.Fatal("a live model with a reloadable source must schedule ticks")
	}
}

func TestPathInsideMatchesRepositorySubtrees(t *testing.T) {
	if !pathInside("/repo", "/repo") || !pathInside("/repo/internal", "/repo") {
		t.Fatal("repository containment rejected a real child")
	}
	if pathInside("/repo-other", "/repo") || pathInside("", "/repo") || pathInside("/repo", "") {
		t.Fatal("repository containment accepted an unrelated path")
	}
}
