package tui

import (
	"image"
	"strings"
	"time"

	"bloomfx.dev/bloom/canvas"
	"bloomfx.dev/bloom/fx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	motionFrameRate      = 30
	motionMinFrame       = 2
	motionMaxDuration    = time.Second
	motionReloadDuration = 350 * time.Millisecond
	motionThemeDuration  = 300 * time.Millisecond
	motionBurstDuration  = 800 * time.Millisecond
)

type motionFrameMsg struct{ at time.Time }

type motionTrigger int

const (
	motionTriggerReloadApplied motionTrigger = iota
	motionTriggerThemeChanged
	motionTriggerAgentConnected
)

type motionRun struct {
	effect   fx.Effect
	started  time.Time
	duration time.Duration
	rect     image.Rectangle
	// base is the previously displayed plain frame painted under the
	// effect's surface; empty paints over a blank canvas.
	base string
}

func (run *motionRun) progress(now time.Time) float64 {
	if run.duration <= 0 {
		return 1
	}
	elapsed := now.Sub(run.started)
	if elapsed <= 0 {
		return 0
	}
	p := float64(elapsed) / float64(run.duration)
	return min(max(p, 0), 1)
}

func (run *motionRun) expired(now time.Time) bool {
	return now.Sub(run.started) >= run.duration
}

func paintMotion(view string, run *motionRun, now time.Time) string {
	if run == nil || run.effect == nil {
		return view
	}
	t := run.progress(now)
	if t >= 1 {
		return view
	}
	method := ansi.GraphemeWidth
	c := canvas.Parse(view, method)
	if c.Width() < 1 || c.Height() < 1 {
		return view
	}
	var frame *canvas.Canvas
	if run.base != "" {
		frame = canvas.Parse(run.base, method)
		if frame.Width() != c.Width() || frame.Height() != c.Height() {
			return view
		}
	} else {
		frame = canvas.New(c.Width(), c.Height(), method)
	}
	env := canvas.DefaultEnv
	surface := c.TravelLayer(run.rect, run.rect, frame.Bounds(), frame, env, &canvas.Mixer{})
	run.effect.Apply(surface, t)
	frame.Composite(surface, frame.Bounds())
	painted := strings.Split(frame.Render(), "\n")
	rows := strings.Split(view, "\n")
	for y := run.rect.Min.Y; y < run.rect.Max.Y && y < len(rows) && y < len(painted); y++ {
		rows[y] = painted[y]
	}
	return strings.Join(rows, "\n")
}

func motionTick() tea.Cmd {
	return tea.Tick(time.Second/motionFrameRate, func(at time.Time) tea.Msg { return motionFrameMsg{at: at} })
}

// startMotion replaces any active transition with the bloom effect for the
// trigger. It is inert while motion is off or the frame is too small to
// paint, so every non-interactive surface renders plainly.
func (m *reviewModel) startMotion(trigger motionTrigger) {
	if !m.motionOn || m.width < motionMinFrame || m.height < motionMinFrame {
		return
	}
	full := image.Rect(0, 0, m.width, m.height)
	run := &motionRun{started: time.Now(), rect: full}
	switch trigger {
	case motionTriggerReloadApplied:
		run.effect = fx.Unfold{}
		run.duration = motionReloadDuration
	case motionTriggerThemeChanged:
		run.effect = fx.Wave{From: fx.TopLeft}
		run.duration = motionThemeDuration
		run.base = m.renderedPlain()
	case motionTriggerAgentConnected:
		// particles leap from the footer cell where the harness chip
		// appears; burst glyphs paint over filled cells, unlike ripple rings
		run.effect = fx.Burst{
			At:    image.Pt(3, max(m.height-1, 0)),
			Count: 24,
			Seed:  uint32(time.Now().UnixNano()),
		}
		run.duration = motionBurstDuration
	default:
		return
	}
	m.motion = run
}

// updateMotion advances the active transition on a frame tick and keeps the
// loop alive only while the deadline is unreached.
func (m reviewModel) updateMotion(message motionFrameMsg) (tea.Model, tea.Cmd) {
	if m.motion == nil {
		return m, nil
	}
	if m.motion.expired(message.at) {
		m.motion = nil
		return m, nil
	}
	return m, motionTick()
}

// renderedPlain returns the last plainly rendered frame, the base a theme
// wave paints over.
func (m reviewModel) renderedPlain() string {
	if m.plainCache == nil {
		return ""
	}
	return *m.plainCache
}

// motionTickCmd keeps the frame loop alive only while a transition runs.
func (m reviewModel) motionTickCmd() tea.Cmd {
	if m.motion != nil {
		return motionTick()
	}
	return nil
}
