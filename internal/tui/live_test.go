package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hangarbay/chunk/internal/bridge"
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/source"
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/testkit"
	"github.com/google/uuid"
)

// gitRepo builds a real one-commit repository with a dirty working tree, so
// the source watch reads actual Git output.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cklive")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=chunk", "GIT_AUTHOR_EMAIL=chunk@example.com",
			"GIT_COMMITTER_NAME=chunk", "GIT_COMMITTER_EMAIL=chunk@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	run("add", "main.go")
	run("commit", "-q", "-m", "seed")
	return dir
}

func liveSession(t *testing.T, st *store.Store, repo string) (*inlineLoop, *sessionService, *session.Server) {
	t.Helper()
	socket := testkit.SocketPath(t, "live.sock")
	load := func() ([]byte, error) { return source.LoadWorkspace(repo, source.Options{}) }
	patch, err := load()
	if err != nil {
		t.Fatal(err)
	}
	model := newReviewModel(patch, false)
	model.reload = load
	model.store = st
	model.sessionRepo = repo
	model.autoConnect = true
	model.autoRefresh = true
	model.liveEvery = time.Millisecond
	row := store.SessionRow{ID: uuid.NewString(), RepoRoot: repo, SessionPath: repo,
		PID: os.Getpid(), Socket: socket, Build: session.Build, State: store.StateActive,
		StartedAt: nowStamp()}
	if err := st.UpsertSession(row); err != nil {
		t.Fatal(err)
	}
	service := &sessionService{st: st, row: row}
	model.sessionID = row.ID
	service.epoch.Store(0)
	loop := &inlineLoop{model: &model}
	service.sender.Store(loop)
	model.epochSync = func(epoch int) { service.setState(store.StateActive, epoch) }
	srv, err := session.NewServer(service, func(update session.Binding) {
		loop.Send(agentBindingMsg(update))
	})
	if err != nil {
		t.Fatal(err)
	}
	model.eventSink = func(event session.Event) { srv.Publish(event) }
	model.revokeBridge = srv.Revoke
	model.unblockBridge = srv.Unblock
	go srv.Serve()
	t.Cleanup(func() { srv.Close(); service.shutdown(srv) })
	return loop, service, srv
}

// TestLiveAutoPairBindsAmbiguousBridge proves the review-side pairing pass:
// with two live sessions on one repository the bridge cannot pick one on its
// own, yet an open review claims a waiting agent without the user pressing a.
func TestLiveAutoPairBindsAmbiguousBridge(t *testing.T) {
	dir := gitRepo(t)
	st, err := store.Open(filepath.Join(dir, "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	loop, service, _ := liveSession(t, st, dir)
	// a second *live* session on the same root makes the bridge's own match
	// ambiguous, so it will not bind without a request from the review
	liveSession(t, st, dir)

	b := bridge.New(bridge.Options{WorkingDir: dir, StorePath: filepath.Join(dir, "chunk.db"),
		Author: "crush", Harness: "crush", HarnessExplicit: true,
		LogPath: filepath.Join(dir, "mcp.log")})
	defer b.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// the first bind opens the store and registers presence, then refuses to
	// guess between the two candidate sessions
	if err := b.Bind(ctx); err == nil {
		t.Fatal("the bridge bound despite two candidate sessions")
	}

	loop.Write(func(m *reviewModel) {
		updated, _ := m.Update(liveTickMsg{})
		*m = updated.(reviewModel)
	})
	if _, err := st.FetchBindRequest(bridgeIDFor(t, st, dir)); err != nil {
		t.Fatalf("no bind request queued for the waiting bridge: %v", err)
	}
	if !b.ApplyBindRequest() {
		t.Fatal("the bridge did not consume the review's bind request")
	}
	if err := b.Bind(ctx); err != nil {
		t.Fatalf("bridge bind after the request: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		bound := false
		loop.Read(func(m *reviewModel) { bound = m.agentBound && m.agentWriter })
		if bound {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	loop.Read(func(m *reviewModel) {
		if !m.agentBound || !m.agentWriter {
			t.Fatalf("review never saw the bridge connect: bound=%v writer=%v", m.agentBound, m.agentWriter)
		}
		if !strings.Contains(ansiStrip(lastViewRow(t, *m)), "chunk → crush") {
			t.Fatalf("footer missing the paired harness: %q", ansiStrip(lastViewRow(t, *m)))
		}
	})
	if writer := service.Row().WriterPID; writer != os.Getpid() {
		t.Fatalf("writer_pid = %d, want the bridge process %d", writer, os.Getpid())
	}
}

// bridgeIDFor finds the presence row for one working directory.
func bridgeIDFor(t *testing.T, st *store.Store, cwd string) string {
	t.Helper()
	bridges, err := st.FetchLiveBridges(8 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range bridges {
		if row.CWD == cwd {
			return row.ID
		}
	}
	t.Fatalf("no live bridge presence for %s", cwd)
	return ""
}

// TestLiveAutoRefreshPicksUpWorkingTreeEdit proves the source watch against a
// real repository: an edit made outside chunk reaches the review unasked.
func TestLiveAutoRefreshPicksUpWorkingTreeEdit(t *testing.T) {
	dir := gitRepo(t)
	st, err := store.Open(filepath.Join(dir, "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	loop, service, _ := liveSession(t, st, dir)
	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		seen := false
		loop.Read(func(m *reviewModel) {
			seen = strings.Contains(m.patch, "func main()")
		})
		if seen {
			break
		}
		// drive one heartbeat, as the live loop would
		loop.Write(func(m *reviewModel) {
			updated, cmd := m.Update(liveTickMsg{})
			*m = updated.(reviewModel)
			if cmd == nil {
				return
			}
			if message, ok := cmd().(liveReadMsg); ok {
				updated, _ = m.Update(message)
				*m = updated.(reviewModel)
			}
		})
		time.Sleep(10 * time.Millisecond)
	}
	loop.Read(func(m *reviewModel) {
		if !strings.Contains(m.patch, "func main()") {
			t.Fatalf("the working-tree edit never reached the review: %q", m.patch)
		}
		if m.epoch < 1 {
			t.Fatalf("auto reload did not bump the review epoch: %d", m.epoch)
		}
	})
	if epoch := service.CurrentEpoch(); epoch < 1 {
		t.Fatalf("session epoch = %d, want at least 1", epoch)
	}
}
