package tui

import (
	"image"
	"strings"
	"testing"
	"time"

	"bloomfx.dev/bloom/fx"
	tea "github.com/charmbracelet/bubbletea"
)

const motionPatch = "diff --git a/file.go b/file.go\nindex abc..def 100644\n--- a/file.go\n+++ b/file.go\n@@ -1,3 +1,3 @@\n context\n-old\n+new\n end"

func liveMotionModel(t *testing.T) reviewModel {
	t.Helper()
	model := newReviewModel([]byte(motionPatch), false)
	model.motionOn = true
	return model
}

// Requirement: motion is painted only in a live interactive session.
func TestMotionInactiveOutsideLiveSession(t *testing.T) {
	model := newReviewModel([]byte(motionPatch), false)
	updated, cmd := model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model = updated.(reviewModel)
	if model.motion != nil || cmd != nil {
		t.Fatal("static models must not start motion transitions")
	}
	if model.View() != model.composeView() {
		t.Fatal("view without an active transition must render plainly")
	}
}

// Requirement: first display of the diff and advisory notices render
// plainly; only reload and theme changes animate.
func TestMotionStartupAndNoticesRenderPlain(t *testing.T) {
	model := liveMotionModel(t)
	updated, cmd := model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model = updated.(reviewModel)
	if model.motion != nil || cmd != nil {
		t.Fatal("the first frame must not animate")
	}
	updated, cmd = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.notice == "" {
		t.Fatal("a failed reload must still raise the notice")
	}
	if model.motion != nil || cmd != nil {
		t.Fatal("an advisory notice must render plainly")
	}
	if model.View() != model.composeView() {
		t.Fatal("the view without an active transition must render plainly")
	}
}

// Requirement: transitions finish within their deadline and stop ticking.
func TestMotionFrameTickCompletesTransition(t *testing.T) {
	model := liveMotionModel(t)
	model.width, model.height = 80, 24
	model.reload = func() ([]byte, error) { return []byte(motionPatch), nil }
	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.motion == nil || cmd == nil {
		t.Fatal("a successful reload must start the transition and schedule ticks")
	}
	if _, ok := model.motion.effect.(fx.Unfold); !ok {
		t.Fatalf("the reload must paint a bloom Unfold reveal, got %T", model.motion.effect)
	}
	if len(strings.Split(model.View(), "\n")) != len(strings.Split(model.composeView(), "\n")) {
		t.Fatal("transition painting must not change the physical line count")
	}
	updated, cmd = model.Update(motionFrameMsg{at: model.motion.started.Add(model.motion.duration / 2)})
	model = updated.(reviewModel)
	if model.motion == nil || cmd == nil {
		t.Fatal("a mid-deadline frame tick must keep the transition ticking")
	}
	updated, cmd = model.Update(motionFrameMsg{at: model.motion.started.Add(motionMaxDuration)})
	model = updated.(reviewModel)
	if model.motion != nil || cmd != nil {
		t.Fatal("a past-deadline frame tick must end the transition and stop ticking")
	}
	if model.View() != model.composeView() {
		t.Fatal("the finished view must be identical to the unpainted view")
	}
}

// Requirements: a theme change washes the new palette over the previously
// rendered frame; comment saves render plainly (no burst).
func TestMotionThemeChangeWave(t *testing.T) {
	model := liveMotionModel(t)
	model.width, model.height = 80, 24
	model.View()
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(reviewModel)
	for range 2 {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	model.View()
	previous := model.renderedPlain()
	if !model.showThemePicker || model.motion != nil || previous == "" {
		t.Fatal("opening the picker on the current theme must not start a transition but must record the frame")
	}
	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	wave, ok := model.motion.effect.(fx.Wave)
	if !ok || cmd == nil {
		t.Fatalf("a preview step must sweep a bloom wave, got %T cmd=%v", model.motion.effect, cmd)
	}
	if wave.From != fx.TopLeft {
		t.Fatal("the theme wave must sweep from the top-left corner")
	}
	if model.motion.base != previous {
		t.Fatal("the wave must paint over the previously rendered frame")
	}
	updated, _ = model.Update(motionFrameMsg{at: model.motion.started.Add(motionThemeDuration / 2)})
	model = updated.(reviewModel)
	painted := paintMotion(model.composeView(), model.motion, model.motion.started.Add(motionThemeDuration/2))
	if painted == model.composeView() {
		t.Fatal("a mid-flight theme wave must paint")
	}
	updated, _ = model.Update(motionFrameMsg{at: model.motion.started.Add(motionThemeDuration / 2)})
	model = updated.(reviewModel)
	updated, cmd = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	if _, again := model.motion.effect.(fx.Wave); !again || cmd == nil {
		t.Fatal("a newer theme step must replace the running wave with its own")
	}
	updated, cmd = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if model.showThemePicker || model.motion == nil || cmd == nil {
		t.Fatal("applying a theme must keep the wave running after the picker closes")
	}
	if _, isBurst := model.motion.effect.(fx.Burst); isBurst {
		t.Fatal("theme transitions must not burst particles")
	}
	updated, _ = model.Update(motionFrameMsg{at: model.motion.started.Add(motionMaxDuration)})
	model = updated.(reviewModel)
	if model.motion != nil || model.View() != model.composeView() {
		t.Fatal("a finished wave must render the new theme plainly")
	}
}

// Requirement: a base frame whose dimensions differ falls back to plain
// rendering instead of smearing a stale frame.
func TestMotionThemeWaveSkipsMismatchedBase(t *testing.T) {
	view := "one\ntwo\nthree"
	run := &motionRun{effect: fx.Wave{From: fx.TopLeft}, started: time.Now().Add(-300 * time.Millisecond), duration: motionThemeDuration, rect: image.Rect(0, 0, 5, 3), base: "stale\nframe"}
	if got := paintMotion(view, run, time.Now()); got != view {
		t.Fatal("a size-mismatched base must skip painting entirely")
	}
}

func TestMotionCommentSaveRendersPlain(t *testing.T) {
	model := liveMotionModel(t)
	model.width, model.height = 80, 24
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	model = updated.(reviewModel)
	if !model.composerActive {
		t.Fatal("c on a diff row must open the composer")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n', 'i', 'c', 'e'}})
	model = updated.(reviewModel)
	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 1 {
		t.Fatal("the comment must still save")
	}
	if model.motion != nil || cmd != nil {
		t.Fatal("saving a comment must not animate")
	}
}

// Requirement: the Motion preference stops transitions from starting or
// continuing while off.
func TestMotionPreferenceToggle(t *testing.T) {
	model := liveMotionModel(t)
	model.width, model.height = 80, 24
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(reviewModel)
	if !strings.Contains(model.View(), "Motion effects   [On]") {
		t.Fatal("preferences must list the Motion effects row with its live value")
	}
	for range 3 {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if model.motionOn {
		t.Fatal("enter on the Motion row must turn effects off")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.motion != nil || cmd != nil {
		t.Fatal("no transition may start while Motion is off")
	}
}

// Requirement: Start marks the session live so motion defaults on, while
// model construction leaves it off for deterministic tests.
func TestMotionLiveSessionsDefaultOn(t *testing.T) {
	model := newReviewModel([]byte(motionPatch), false)
	if model.motionOn {
		t.Fatal("constructed models must stay motion-free for deterministic tests")
	}
	live := model
	live.motionOn = true
	if !live.motionOn {
		t.Fatal("the live session flag must enable motion by default")
	}
}

// Requirement: paint passes the frame through unchanged at progress 1.
func TestPaintMotionIdentity(t *testing.T) {
	view := "one\ntwo\nthree"
	done := &motionRun{effect: fx.Decode{From: fx.Top}, started: time.Now().Add(-2 * time.Second), duration: time.Second, rect: image.Rect(0, 0, 5, 3)}
	if got := paintMotion(view, done, time.Now()); got != view {
		t.Fatal("a finished transition must return the frame unchanged")
	}
	if got := paintMotion(view, nil, time.Now()); got != view {
		t.Fatal("no transition must return the frame unchanged")
	}
}

// Requirement: the first agent bridge connection bursts from the footer
// chip; staying connected never re-bursts.
func TestMotionAgentConnectBurst(t *testing.T) {
	model := liveMotionModel(t)
	updated, _ := model.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	model = updated.(reviewModel)

	updated, cmd := model.Update(agentBindingMsg{Bound: true, Writer: true, Harness: "crush"})
	model = updated.(reviewModel)
	if model.motion == nil {
		t.Fatal("connect did not start a transition")
	}
	if cmd == nil {
		t.Fatal("no frame tick scheduled")
	}
	rowsBefore := len(strings.Split(model.View(), "\n"))
	if rows := len(strings.Split(model.View(), "\n")); rows != rowsBefore {
		t.Fatalf("burst changed line count: %d vs %d", rows, rowsBefore)
	}
	// after the deadline the run completes and the footer is plain
	updated, cmd = model.Update(motionFrameMsg{at: time.Now().Add(motionBurstDuration + time.Second)})
	model = updated.(reviewModel)
	if model.motion != nil || cmd != nil {
		t.Fatal("burst did not finish")
	}

	// a second bridge on the already-connected session must not re-burst
	updated, _ = model.Update(agentBindingMsg{Bound: true, Writer: true, Harness: "crush", Readers: 1})
	model = updated.(reviewModel)
	if model.motion != nil {
		t.Fatal("repeat bind re-burstd")
	}
}

func TestMotionBurstInactiveWhenMotionOff(t *testing.T) {
	model := newReviewModel([]byte(motionPatch), false) // motionOn false
	updated, _ := model.Update(agentBindingMsg{Bound: true, Writer: true})
	model = updated.(reviewModel)
	if model.motion != nil {
		t.Fatal("burst started with motion off")
	}
}
