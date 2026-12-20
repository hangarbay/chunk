package tui

import (
	"strings"
	"time"

	"github.com/hangarbay/chunk/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

// liveInterval is the fixed cadence of the unattended pairing pass that
// connects a waiting bridge in the reviewed repository. It matches the bridge
// heartbeat so a bind request lands within one beat.
const liveInterval = 2 * time.Second

// maxPairAttempts bounds how many consecutive bind requests one unchanged
// bridge presence row may collect before this review leaves it alone.
const maxPairAttempts = 3

// liveTickMsg is the unattended heartbeat: it runs the bridge pairing pass.
// Review content itself never reloads on a timer, only when the user refreshes
// or a bridge reloads the session.
type liveTickMsg struct{}

// liveTickCmd arms the pairing heartbeat. Models built without a live session
// never schedule it, so rendered views stay deterministic in tests.
func (m reviewModel) liveTickCmd() tea.Cmd {
	if !m.autoConnect {
		return nil
	}
	every := m.liveEvery
	if every <= 0 {
		every = liveInterval
	}
	return func() tea.Msg {
		<-time.After(every)
		return liveTickMsg{}
	}
}

func (m *reviewModel) updateLiveTick() tea.Cmd {
	if m.autoConnect && m.store != nil && m.sessionID != "" && m.sessionRepo != "" {
		if bridges, err := m.store.FetchLiveBridges(agentLiveness); err == nil {
			m.prunePairAttempts(bridges)
			m.tryAutoPair(bridges)
		}
	}
	return m.liveTickCmd()
}

// tryAutoPair pairs this review with the newest waiting bridge whose working
// directory lies inside the reviewed repository, so an agent started in the
// same directory connects without the user opening the picker. Bridges this
// review severed, or already bound elsewhere, are left alone.
func (m *reviewModel) tryAutoPair(bridges []store.BridgeRow) {
	if !m.autoConnect || m.store == nil || m.sessionID == "" || m.sessionRepo == "" {
		return
	}
	// A user-picked connect that has not landed yet outranks the automatic pass.
	if m.agentBoundCount() > 0 || m.connectAgent || m.pendingBind != "" {
		return
	}
	candidate, ok := m.autoPairCandidate(bridges)
	if !ok {
		return
	}
	if _, err := m.store.FetchBindRequest(candidate.ID); err == nil {
		// One request per bridge at a time: an unconsumed row means the
		// bridge is busy or gone, not that pairing should stack up.
		return
	}
	key := pairAttemptKey(candidate)
	if m.pairTries[key] >= maxPairAttempts {
		return
	}
	if m.pairTries == nil {
		m.pairTries = map[string]int{}
	}
	m.pairTries[key]++
	if err := m.store.PutBindRequest(store.BindRequest{BridgeID: candidate.ID,
		SessionID: m.sessionID, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		return
	}
	m.logf("auto-pair queued bridge=%s pid=%d attempt=%d", candidate.ID, candidate.PID, m.pairTries[key])
}

// autoPairCandidate picks the newest-started waiting bridge rooted inside the
// reviewed repository.
func (m reviewModel) autoPairCandidate(bridges []store.BridgeRow) (store.BridgeRow, bool) {
	var pick store.BridgeRow
	found := false
	for _, bridge := range bridges {
		if bridge.ID == "" || bridge.BoundTo != "" {
			continue
		}
		if m.disconnected[bridge.PID] {
			continue
		}
		if !pathInside(bridge.CWD, m.sessionRepo) {
			continue
		}
		if !found || !bridgeStarted(bridge).Before(bridgeStarted(pick)) {
			pick, found = bridge, true
		}
	}
	return pick, found
}

// pairAttemptKey ties the retry budget to one bridge process incarnation, so
// restarting the agent starts pairing over.
func pairAttemptKey(bridge store.BridgeRow) string {
	return bridge.ID + "\x00" + bridge.StartedAt
}

// prunePairAttempts forgets retry budgets for bridges no longer live.
func (m *reviewModel) prunePairAttempts(bridges []store.BridgeRow) {
	if len(m.pairTries) == 0 {
		return
	}
	live := make(map[string]bool, len(bridges))
	for _, bridge := range bridges {
		live[pairAttemptKey(bridge)] = true
	}
	for key := range m.pairTries {
		if !live[key] {
			delete(m.pairTries, key)
		}
	}
}

// pathInside reports whether dir is root itself or lies beneath it.
func pathInside(dir, root string) bool {
	if dir == "" || root == "" {
		return false
	}
	if dir == root {
		return true
	}
	return strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/")
}

// logf records an unattended-pass event in the session control log.
func (m reviewModel) logf(format string, args ...any) {
	if m.eventLog == nil {
		return
	}
	m.eventLog(format, args...)
}
