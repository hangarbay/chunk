//go:build integration

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	steep "getsteep.dev/steep"
	"getsteep.dev/steep/reel/vt"
	"github.com/creack/pty"
)

var chunkBinary string

// ptyErr records whether this machine can allocate pseudo-terminals; when it
// cannot (sandboxes), every harness test skips with the environment reason.
var ptyErr error

func TestMain(m *testing.M) {
	if master, slave, err := pty.Open(); err != nil {
		ptyErr = err
	} else {
		_ = master.Close()
		_ = slave.Close()
	}
	if ptyErr == nil {
		dir, err := os.MkdirTemp("", "chunk-integration")
		if err != nil {
			fmt.Fprintln(os.Stderr, "integration: temp dir:", err)
			os.Exit(1)
		}
		chunkBinary = filepath.Join(dir, "chunk")
		build := exec.Command("go", "build", "-o", chunkBinary, ".")
		build.Stderr = os.Stderr
		if err := build.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "integration: build chunk:", err)
			os.Exit(1)
		}
		defer func() { _ = os.RemoveAll(dir) }()
	}
	code := m.Run()
	_ = os.RemoveAll(filepath.Dir(chunkBinary))
	os.Exit(code)
}

func requirePTY(t *testing.T) {
	t.Helper()
	if ptyErr != nil {
		t.Skipf("pseudo-terminal unavailable: %v", ptyErr)
	}
}

// newRepoFixture builds a disposable git repository whose working tree holds
// deterministic changes: a modified first half and a unique BOTTOMLINE added
// far enough down that it is off-screen at harness window sizes.
func newRepoFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=chunk", "GIT_AUTHOR_EMAIL=chunk@test", "GIT_COMMITTER_NAME=chunk", "GIT_COMMITTER_EMAIL=chunk@test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	var base strings.Builder
	for index := 1; index <= 12; index++ {
		fmt.Fprintf(&base, "line %d\n", index)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte(base.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "base")
	var dirty strings.Builder
	dirty.WriteString("line 1\nTWO EDITED\n")
	for index := 3; index <= 12; index++ {
		fmt.Fprintf(&dirty, "line %d\n", index)
	}
	for index := 13; index <= 70; index++ {
		fmt.Fprintf(&dirty, "padding %d\n", index)
	}
	dirty.WriteString("BOTTOMLINE\n")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte(dirty.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func launchChunk(t *testing.T, dir string, args []string, opts ...steep.Option) *steep.Harness {
	t.Helper()
	requirePTY(t)
	all := append([]steep.Option{
		steep.WithWindowSize(100, 16),
		steep.WithColor(steep.ColorTrueColor),
		steep.WithTimeout(45 * time.Second),
	}, opts...)
	cmd := exec.Command(chunkBinary, args...)
	cmd.Dir = dir
	return steep.NewExecHarness(t, cmd, all...)
}

// Requirement: integration harness runs the packaged binary on an emulated
// terminal and the app restores the terminal on quit.
func TestIntegrationReviewLifecycle(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), nil)
	h.Wait("tracked.txt")
	h.Assert("TWO EDITED")
	h.Assert("q quit")
	if !h.IsAltScreen() {
		t.Fatal("the review must take the alternate screen")
	}
	h.Key("q")
	if status := h.ExitStatus(); status != 0 {
		t.Fatalf("q must exit cleanly, status=%d", status)
	}
	if h.IsAltScreen() {
		t.Fatal("quitting must restore the primary screen")
	}
}

// Requirement: real wheel events travel through the terminal protocol and
// scroll the diff stream.
func TestIntegrationMouseWheelScrolls(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), nil)
	h.Wait("tracked.txt")
	h.AssertNot("BOTTOMLINE")
	for range 25 {
		h.Wheel(vt.MouseWheelDown, 50, 8)
	}
	h.Wait("BOTTOMLINE")
	for range 25 {
		h.Wheel(vt.MouseWheelUp, 50, 8)
	}
	h.Wait("line 1")
	h.WaitNot("BOTTOMLINE")
}

// Requirement: a real click selects a diff row and the comment flow works
// end to end, ending in the pending-notes banner.
func TestIntegrationClickCommentFlow(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), nil)
	h.Wait("tracked.txt")
	h.LeftClick(10, 3)
	h.Key("c")
	h.Wait("Add comment")
	h.Type("fix here")
	h.Key("ctrl+s")
	h.Wait("note pending")
	h.Wait("Comment L")
	h.Key("q")
	h.WaitFinished()
}

// Requirement: resize reflows the layout without losing notes.
func TestIntegrationResizeKeepsNotes(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), nil)
	h.Wait("tracked.txt")
	h.LeftClick(10, 3)
	h.Key("c")
	h.Wait("Add comment")
	h.Type("keep me")
	h.Key("ctrl+s")
	h.Wait("note pending")
	h.Resize(120, 12)
	h.WaitSettle()
	h.AssertHeight(12)
	h.AssertWidth(120)
	h.Assert("note pending")
	h.Assert("keep me")
	h.Key("q")
	h.WaitFinished()
}

// Requirement: theme switching is stable end to end, wave animation and all.
func TestIntegrationThemeSwitch(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), nil)
	h.Wait("tracked.txt")
	h.Key("/")
	h.Wait("Preferences")
	h.KeyDown()
	h.KeyDown()
	h.Key("enter") // open the theme picker on the current default
	h.Wait("Themes")
	h.Key("enter") // apply the previewed tint
	h.WaitSettle()
	h.Wait("q quit")
	h.Key("q") // quitting stays available while the pane is open
	h.WaitFinished()
}

// Requirement: the static output mode runs through the real binary without
// entering the alternate screen. The patch scrolls the header off-screen
// before the harness can sample it, so assertions run against the finished
// session's surviving tail, and the diff content itself is covered by the
// cli package tests.
func TestIntegrationStaticPrintsPatch(t *testing.T) {
	h := launchChunk(t, newRepoFixture(t), []string{"--static"})
	if status := h.ExitStatus(); status != 0 {
		t.Fatalf("static output must exit cleanly, status=%d", status)
	}
	h.Assert("+BOTTOMLINE")
	if h.IsAltScreen() {
		t.Fatal("static output must not take the alternate screen")
	}
}
