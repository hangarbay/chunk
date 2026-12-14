package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hangarbay/chunk/internal/store"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// agentLiveness is how long a bridge heartbeat keeps it selectable; the
// bridge refreshes it every discovery interval (2s).
const agentLiveness = 8 * time.Second

// openConnectAgent lists live `chunk mcp` processes so the user can pair
// this review with one of them regardless of directory relationships.
func (m *reviewModel) openConnectAgent() {
	if m.store == nil || m.sessionID == "" {
		m.notice = "Connect needs a store-backed session"
		return
	}
	bridges, err := m.store.FetchLiveBridges(agentLiveness)
	if err != nil {
		m.notice = "Connect unavailable: " + err.Error()
		return
	}
	if len(bridges) == 0 {
		m.notice = "No live agents found — start your agent host in this directory"
		return
	}
	m.connectAgent = true
	m.bridges = bridges
	m.bridgePick = 0
}

func (m *reviewModel) updateConnectAgent(key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "esc", "a":
		m.connectAgent = false
	case "up", "k":
		m.bridgePick = max(0, m.bridgePick-1)
	case "down", "j":
		m.bridgePick = min(len(m.bridges)-1, m.bridgePick+1)
	case "enter", " ", "d":
		m.sendToggleRequest()
	}
	return m.takePendingNotice()
}

// takePendingNotice surfaces the tick scheduled by setNotice during this
// key handling.
func (m *reviewModel) takePendingNotice() tea.Cmd {
	cmd := m.pendingNotice
	m.pendingNotice = nil
	return cmd
}

// sendToggleRequest connects a waiting bridge to this session, or disconnects
// the one already bound here (Enter on a connected row releases it and
// holds it off until an explicit connect).
func (m *reviewModel) sendToggleRequest() {
	if m.bridgePick < 0 || m.bridgePick >= len(m.bridges) {
		return
	}
	bridge := m.bridges[m.bridgePick]
	now := time.Now().UTC().Format(time.RFC3339Nano)
	m.connectAgent = false
	if bridge.BoundTo == m.sessionID {
		if bridge.ID == m.pinnedBridge {
			m.pinnedBridge = ""
		}
		m.pendingBind = ""
		// The live session severs the connection outright; the bridge notices
		// the closed stream and clears its presence on the next heartbeat.
		_ = m.store.ClearBridgeBinding(bridge.ID)
		m.revokeBridgePid(bridge.PID)
		m.pendingNotice = m.setNotice(fmt.Sprintf("Disconnected %s (pid %d)", bridgeLabel(bridge), bridge.PID))
		return
	}
	if err := m.store.PutBindRequest(store.BindRequest{BridgeID: bridge.ID,
		SessionID: m.sessionID, CreatedAt: now}); err != nil {
		m.pendingNotice = m.setNotice("Connect request failed: " + err.Error())
		return
	}
	// an explicit pick also lifts any revocation and outranks the
	// newest-started bridge in supersession
	m.unblockBridgePid(bridge.PID)
	m.pinnedBridge = bridge.ID
	m.pendingBind = bridge.ID
	m.pendingNotice = m.setNotice(fmt.Sprintf("Connect request sent to %s (pid %d)", bridgeLabel(bridge), bridge.PID))
}

func bridgeLabel(bridge store.BridgeRow) string {
	if bridge.Harness != "" {
		return bridge.Harness
	}
	if bridge.Author != "" {
		return bridge.Author
	}
	return "agent"
}

// supersedeSameHarness keeps at most 1 live connection per agent harness on
// this session: the newest-started bridge wins, and every other same-harness
// bridge is cut off the session directly. Bridges of different harnesses
// never supersede each other.
func (m *reviewModel) supersedeSameHarness() {
	if m.store == nil || m.sessionID == "" {
		return
	}
	bridges, err := m.store.FetchLiveBridges(agentLiveness)
	if err != nil {
		return
	}
	byLabel := map[string][]store.BridgeRow{}
	for _, bridge := range bridges {
		if bridge.BoundTo == m.sessionID {
			label := bridgeLabel(bridge)
			byLabel[label] = append(byLabel[label], bridge)
		}
	}
	for _, group := range byLabel {
		if len(group) < 2 {
			continue
		}
		sort.SliceStable(group, func(i, j int) bool {
			return bridgeStarted(group[i]).Before(bridgeStarted(group[j]))
		})
		keep := group[len(group)-1]
		for _, bridge := range group {
			if bridge.ID == m.pinnedBridge {
				keep = bridge
				break
			}
		}
		for _, bridge := range group {
			if bridge.ID == keep.ID {
				continue
			}
			_ = m.store.ClearBridgeBinding(bridge.ID)
			m.revokeBridgePid(bridge.PID)
		}
	}
}

// revokeBridgePid severs the bridge off the update loop: Revoke publishes a
// binding update through the program, which must not re-enter the loop while
// it is still executing this update.
func (m *reviewModel) revokeBridgePid(pid int) {
	if pid <= 0 {
		return
	}
	// A severed bridge is one the user (or supersession) chose to cut, so the
	// automatic pairing pass must not quietly put it back.
	if m.disconnected == nil {
		m.disconnected = map[int]bool{}
	}
	m.disconnected[pid] = true
	revoke := m.revokeBridge
	if revoke == nil {
		return
	}
	go revoke(pid)
}

func (m *reviewModel) unblockBridgePid(pid int) {
	if m.disconnected != nil {
		delete(m.disconnected, pid)
	}
	if m.unblockBridge != nil {
		m.unblockBridge(pid)
	}
}

func bridgeStarted(bridge store.BridgeRow) time.Time {
	if ts, err := time.Parse(time.RFC3339Nano, bridge.StartedAt); err == nil {
		return ts
	}
	return time.Time{}
}

func (m reviewModel) connectAgentsView() string {
	width := min(max(m.width-16, 40), 72)
	p := m.pal()
	rows := []string{p.header.Width(width - 4).MaxWidth(width - 4).Render("Connect agent")}
	for index, bridge := range m.bridges {
		age := "just now"
		if seen, err := time.Parse(time.RFC3339Nano, bridge.SeenAt); err == nil {
			if seconds := int(time.Since(seen).Seconds()); seconds > 5 {
				age = fmt.Sprintf("%ds ago", seconds)
			}
		}
		state := "waiting"
		switch {
		case bridge.BoundTo == m.sessionID:
			state = "connected here"
		case bridge.BoundTo != "":
			state = "connected elsewhere"
		}
		text := fmt.Sprintf("%s %s · %s · pid %d · %s · %s", preferenceMarker(index == m.bridgePick),
			bridgeLabel(bridge), shortenMiddle(bridge.CWD, 28), bridge.PID, state, age)
		style := p.meta.Width(width - 4).MaxWidth(width - 4).MaxHeight(1)
		if index == m.bridgePick {
			style = style.Foreground(p.headerFg).Background(p.selected).Bold(true)
		}
		rows = append(rows, style.Render(text))
	}
	rows = append(rows, p.footer.Width(width-4).MaxWidth(width-4).MaxHeight(1).
		Render("Enter connect/disconnect · Esc cancel"))
	panel := lipgloss.NewStyle().Width(width).Padding(1, 2).
		Border(lipgloss.RoundedBorder()).BorderForeground(p.accent).Background(p.PanelBg)
	return panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

func shortenMiddle(path string, budget int) string {
	if len([]rune(path)) <= budget {
		return path
	}
	runes := []rune(path)
	keep := (budget - 1) / 2
	return "…" + string(runes[len(runes)-keep:])
}

// noticeExpireMsg clears a footer notice after its bounded lifetime.
type noticeExpireMsg struct {
	token int
}

// noticeLifetime bounds how long a footer notice stays without input.
const noticeLifetime = 4 * time.Second

// setNotice shows a transient footer notice and returns the tick that clears
// it, so messages like "Connect request sent" never linger past their news.
func (m *reviewModel) setNotice(text string) tea.Cmd {
	m.notice = text
	if strings.HasPrefix(text, "Connect request sent") || strings.HasPrefix(text, "Disconnected") {
		m.noticeLink = true
	} else {
		m.noticeLink = false
	}
	m.noticeToken++
	token := m.noticeToken
	return func() tea.Msg {
		<-time.After(noticeLifetime)
		return noticeExpireMsg{token: token}
	}
}

// agentBoundCount is every bridge currently connected: the writer plus readers.
func (m reviewModel) agentBoundCount() int {
	if m.agentWriter {
		return m.agentReaders + 1
	}
	return m.agentReaders
}

// noticeIsLinkPending reports whether the shown notice announced a connect or
// disconnect that a bind/release should take over.
func (m reviewModel) noticeIsLinkPending() bool { return m.noticeLink }
