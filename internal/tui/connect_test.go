package tui

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestConnectNoticesExpireAndYieldToBinds(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("a\nb\nc"), false)
	model.width = 90
	model.height = 8
	cmd := model.setNotice("Connect request sent to crush (pid 5)")
	if cmd == nil {
		t.Fatal("link notice must schedule expiry")
	}
	if !model.noticeLink {
		t.Fatal("link flag not set")
	}
	// a stale expiry token must not clear a newer notice
	updated, _ := model.Update(noticeExpireMsg{token: model.noticeToken + 99})
	model = updated.(reviewModel)
	if model.notice == "" {
		t.Fatal("wrong token cleared the notice")
	}
	updated, _ = model.Update(noticeExpireMsg{token: model.noticeToken})
	model = updated.(reviewModel)
	if model.notice != "" {
		t.Fatalf("notice did not expire: %q", model.notice)
	}
	// bind arrival replaces a still-pending link notice
	model.setNotice("Connect request sent to crush (pid 5)")
	updated, _ = model.Update(agentBindingMsg(session.Binding{Bound: true, Writer: true, Harness: "crush"}))
	model = updated.(reviewModel)
	if model.notice != "" {
		t.Fatalf("bind did not clear the pending notice: %q", model.notice)
	}
	row := ansiStrip(lastViewRow(t, model))
	if !strings.Contains(row, "chunk → crush") {
		t.Fatalf("footer lost the harness: %q", row)
	}
	// second bridge connected shows the count
	updated, _ = model.Update(agentBindingMsg(session.Binding{Bound: true, Writer: true, Harness: "crush", Readers: 1}))
	model = updated.(reviewModel)
	if !strings.Contains(ansiStrip(lastViewRow(t, model)), "×2") {
		t.Fatalf("footer missing reader count: %q", ansiStrip(lastViewRow(t, model)))
	}
}

func ansiStrip(s string) string {
	return strings.Join(strings.Fields(ansi.Strip(s)), " ")
}

func seedBoundBridge(t *testing.T, st *store.Store, id, harness, sessionID string, pid int, started time.Time) {
	t.Helper()
	now := time.Now().UTC()
	if err := st.UpsertBridge(store.BridgeRow{ID: id, PID: pid, CWD: "/repo",
		Author: "agent", Harness: harness, BoundTo: sessionID,
		StartedAt: started.Format(time.RFC3339Nano), SeenAt: now.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
}

func TestSupersedeSameHarnessRevokesOthers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	seedBoundBridge(t, st, "old-crush", "crush", "sess-1", 41, now.Add(-time.Hour))
	seedBoundBridge(t, st, "new-crush", "crush", "sess-1", 42, now.Add(-time.Minute))
	seedBoundBridge(t, st, "other", "claude-code", "sess-1", 43, now.Add(-2*time.Hour))
	seedBoundBridge(t, st, "elsewhere", "crush", "sess-2", 44, now.Add(-3*time.Hour))

	model := newReviewModel([]byte("a\nb\nc"), false)
	model.store = st
	model.sessionID = "sess-1"
	var mu sync.Mutex
	var revoked []int
	model.revokeBridge = func(pid int) {
		mu.Lock()
		revoked = append(revoked, pid)
		mu.Unlock()
	}
	updated, _ := model.Update(agentBindingMsg(session.Binding{Bound: true, Writer: true, Harness: "crush", Readers: 2}))
	model = updated.(reviewModel)

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := append([]int(nil), revoked...)
		mu.Unlock()
		if len(got) == 1 {
			if got[0] != 41 {
				t.Fatalf("revoked pids = %v, want only the older crush bridge", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("revoked pids = %v, want only the older crush bridge", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	rows, _ := st.FetchLiveBridges(10 * time.Second)
	for _, row := range rows {
		switch row.ID {
		case "old-crush":
			if row.BoundTo != "" {
				t.Fatalf("revoked bridge still claims a session: %+v", row)
			}
		case "new-crush", "other", "elsewhere":
			if row.BoundTo == "" {
				t.Fatalf("kept bridge lost its binding: %+v", row)
			}
		}
	}
}

func TestSupersedeKeepsExplicitPick(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	seedBoundBridge(t, st, "picked", "crush", "sess-1", 51, now.Add(-time.Hour))
	seedBoundBridge(t, st, "newer", "crush", "sess-1", 52, now.Add(-time.Minute))

	model := newReviewModel([]byte("a\nb\nc"), false)
	model.store = st
	model.sessionID = "sess-1"
	model.pinnedBridge = "picked"
	var mu2 sync.Mutex
	var revoked []int
	model.revokeBridge = func(pid int) {
		mu2.Lock()
		revoked = append(revoked, pid)
		mu2.Unlock()
	}
	model.Update(agentBindingMsg(session.Binding{Bound: true, Writer: true, Harness: "crush", Readers: 1}))

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu2.Lock()
		got := append([]int(nil), revoked...)
		mu2.Unlock()
		if len(got) == 1 {
			if got[0] != 52 {
				t.Fatalf("revoked pids = %v, want only the newest bridge", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("revoked pids = %v, want only the newest bridge", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
