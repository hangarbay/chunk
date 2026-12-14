// Package bridge implements the integrations.mcp spec: `chunk mcp` is the
// stdio bridge mode of the chunk binary. It discovers live sessions from the
// session store by working directory, speaks each session's HTTP control API
// over its private unix socket, and wakes the attached agent over MCP —
// notifications/claude/channel pushes when the host supports them and a poll
// tool as the equal fallback. It persists nothing of its own.
package bridge

import (
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/source"
	"github.com/hangarbay/chunk/internal/store"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// Options configures one bridge process.
type Options struct {
	WorkingDir string
	SessionID  string
	RepoRoot   string
	Author     string
	StorePath  string
	LogPath    string
	// Announce makes bind emit one channel message; silent by default so
	// host restarts never inject a greeting into the chat.
	Announce bool
	// Harness names the agent host shown in the TUI (crush, claude-code...).
	Harness string
	// HarnessExplicit marks a user-supplied harness that the MCP
	// initialize identity must not overwrite.
	HarnessExplicit bool
}

// NoteHarness records the agent host identity the client declared itself in
// the MCP initialize handshake (clientInfo.name). It refreshes presence, and
// when already bound it re-announces to the session so the TUI footer
// upgrades from the placeholder to the real harness without waiting.
func (b *Bridge) NoteHarness(name string) {
	if name == "" {
		return
	}
	b.mu.Lock()
	if b.opts.HarnessExplicit {
		b.mu.Unlock()
		return
	}
	changed := b.opts.Harness != name
	b.opts.Harness = name
	client := b.client
	b.mu.Unlock()
	if !changed {
		return
	}
	b.Logf("harness identified by initialize: %s", name)
	b.heartbeat()
	if client != nil {
		go b.reannounce(client)
	}
}

// reannounce re-runs the session handshake so the bound session records the
// current harness and the TUI footer upgrades from the placeholder.
func (b *Bridge) reannounce(client *session.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.mu.Lock()
	name := b.opts.Harness
	b.mu.Unlock()
	client.Harness = name
	_, _ = client.Handshake(ctx)
}

// DetectHarness infers the agent host from its environment as a fallback
// before the MCP initialize handshake identifies it.
func DetectHarness() string {
	switch {
	case os.Getenv("CRUSH_VERSION") != "" || os.Getenv("CRUSH") == "1" || os.Getenv("AI_AGENT") == "crush":
		return "crush"
	case os.Getenv("CLAUDECODE") == "1" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "":
		return "claude-code"
	}
	return ""
}

// Bridge is the state of one agent-chat connection to zero or one session.
type Bridge struct {
	opts     Options
	st       *store.Store
	repoRoot string
	log      *log.Logger

	id           string
	startedAt    string
	storePath    string
	logfPath     string
	lastStoreErr string
	dbIno        uint64
	mu           sync.Mutex
	client       *session.Client
	row          store.SessionRow
	role         string
	unboundWhy   string
	wakeCursor   string
	delivered    map[string]bool
	pending      []session.NoteView
	epochSeen    int
	onWake       func()
	// bindProbe is a test seam invoked between the bind handshake and
	// publishing the client, reproducing an identification that races the bind.
	bindProbe func()
}

// New opens the store, resolves the working-directory repository root, and
// prepares an unbound bridge. Construction never fails hard: a missing
// store or repository leaves the bridge unbound and reporting.
func New(opts Options) *Bridge {
	if opts.WorkingDir == "" {
		opts.WorkingDir, _ = os.Getwd()
	}
	if opts.Author == "" {
		opts.Author = "agent"
	}
	if opts.Harness == "" {
		opts.Harness = DetectHarness()
	}
	// Until the host identifies itself at MCP initialize, fall back to the
	// author label.
	if opts.Harness == "" {
		opts.Harness = opts.Author
	}
	b := &Bridge{opts: opts, id: uuid.NewString(),
		startedAt: time.Now().UTC().Format(time.RFC3339Nano),
		delivered: map[string]bool{}}
	// Order is the registration contract: the log exists before anything can
	// fail, the store opens with a bounded attempt, and presence lands in the
	// database before stdio serving begins. A failed store open is not fatal:
	// every monitor tick and tool call retries it, so the bridge still
	// registers the moment the database frees up.
	b.openLog()
	b.openStore()
	b.resolveRoot()
	b.Logf("start id=%s cwd=%q repo=%q store=%q author=%q session=%q", b.id, b.opts.WorkingDir, b.repoRoot, b.storePath, b.opts.Author, b.opts.SessionID)
	b.heartbeat()
	return b
}

// ensureStore re-attempts the database open when the startup attempt failed,
// so a transient lock never permanently silences a bridge. Returns whether a
// store handle is available.
func (b *Bridge) ensureStore() bool {
	b.mu.Lock()
	have := b.st != nil
	b.mu.Unlock()
	if have {
		return true
	}
	b.openStore()
	b.mu.Lock()
	have = b.st != nil
	b.mu.Unlock()
	if have {
		b.Logf("store recovered at %s", b.storePath)
		b.resolveRoot()
		b.heartbeat()
	}
	return have
}

// heartbeat refreshes this bridge's presence row so the TUI can offer it
// in the connect picker. Liveness is the freshness of seen_at, so a killed
// bridge vanishes without cleanup.
func (b *Bridge) heartbeat() {
	b.detachStore()
	b.mu.Lock()
	st := b.st
	b.mu.Unlock()
	if st == nil {
		return
	}
	b.mu.Lock()
	bound := ""
	if b.client != nil {
		bound = b.row.ID
	}
	b.mu.Unlock()
	if err := b.st.UpsertBridge(store.BridgeRow{
		ID: b.id, PID: os.Getpid(), CWD: b.opts.WorkingDir,
		Author: b.opts.Author, Harness: b.opts.Harness, BoundTo: bound,
		StartedAt: b.startedAt,
		SeenAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		b.Logf("presence heartbeat failed: %v", err)
	}
}

// Close removes the presence row and releases the session client.
func (b *Bridge) Close() {
	b.mu.Lock()
	if b.client != nil {
		b.client.Close()
		b.client = nil
	}
	b.mu.Unlock()
	if b.st != nil {
		_ = b.st.DeleteBridge(b.id)
	}
}

// ApplyBindRequest consumes a TUI-issued connect request addressed to this
// bridge and pins the session, so the user can pair processes that share no
// directory relationship. The request is deleted before the bind retries.
func (b *Bridge) ApplyBindRequest() bool {
	if !b.ensureStore() {
		return false
	}
	req, err := b.st.FetchBindRequest(b.id)
	if err != nil {
		if !errors.Is(err, store.ErrNoBindRequest) {
			b.Logf("bind request check failed: %v", err)
		}
		return false
	}
	if err := b.st.DeleteBindRequest(b.id); err != nil {
		b.Logf("bind request consume failed: %v", err)
		return false
	}
	b.mu.Lock()
	b.opts.SessionID = req.SessionID
	b.mu.Unlock()
	b.Logf("connect request: pinning session %s", req.SessionID)
	b.markUnbound()
	return true
}

func (b *Bridge) openStore() {
	path := b.opts.StorePath
	b.storePath = path
	if path == "" {
		guessed, err := store.DefaultPath()
		if err != nil {
			b.unboundf("store unavailable: %v", err)
			return
		}
		path = guessed
		b.storePath = path
	}
	st, err := store.Open(path, store.Options{})
	if err != nil {
		b.unboundf("store unavailable: %v", err)
		message := fmt.Sprintf("store open failed path=%s: %v", path, err)
		if message != b.lastStoreErr {
			b.lastStoreErr = message
			b.Logf("%s", message)
		}
		return
	}
	b.st = st
	b.dbIno = fileInode(path)
	if b.lastStoreErr != "" {
		b.lastStoreErr = ""
		b.Logf("store opened at %s", path)
	}
}

// fileInode identifies the database file instance; a mismatch means the
// file was replaced on disk and this handle writes to an orphan.
func fileInode(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return stat.Ino
	}
	return 0
}

// detachStore releases a handle whose database file no longer exists at the
// recorded inode (wiped or recreated ~/.chunk while running).
func (b *Bridge) detachStore() {
	b.mu.Lock()
	st := b.st
	path := b.storePath
	b.mu.Unlock()
	if st == nil {
		return
	}
	if b.dbIno != 0 && fileInode(path) == b.dbIno {
		return
	}
	b.Logf("database replaced or removed at %s, reopening", path)
	b.mu.Lock()
	b.st = nil
	b.dbIno = 0
	b.mu.Unlock()
	_ = st.Close()
	b.ensureStore()
}

func (b *Bridge) resolveRoot() {
	root := b.opts.RepoRoot
	if root == "" {
		found, err := source.FindRepository(b.opts.WorkingDir)
		if err != nil {
			// The agent host usually runs one level above the repository
			// (or the repo is nested inside a plain directory): fall back
			// to matching live sessions under the working directory.
			b.repoRoot = ""
			return
		}
		root = found
	}
	if clean, err := filepath.Abs(root); err == nil {
		root = clean
	}
	b.repoRoot = root
}

// underRoot reports whether path is root itself or lives beneath it.
func underRoot(path, root string) bool {
	if root == "" {
		return false
	}
	if path == root {
		return true
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

func (b *Bridge) openLog() {
	name := fmt.Sprintf("mcp-%d.log", os.Getpid())
	candidates := []string{}
	if b.opts.LogPath != "" {
		candidates = append(candidates, b.opts.LogPath)
	}
	if base, err := store.DefaultDir(); err == nil {
		candidates = append(candidates, filepath.Join(base, "logs", name))
	}
	// Last resorts that exist even when the user state directory or its
	// permissions are hostile to this process.
	candidates = append(candidates,
		filepath.Join(os.TempDir(), "chunk-"+name),
		filepath.Join("/tmp", "chunk-"+name))
	for _, path := range candidates {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			continue
		}
		b.log = log.New(file, "chunk-mcp ", log.LstdFlags|log.Lmsgprefix)
		b.logfPath = path
		if path != candidates[len(candidates)-1] && b.opts.LogPath == "" {
			// note the destination so a relocated log is findable
			b.log.Printf("log file %s", path)
		}
		return
	}
	// Never fail silently: stderr as last resort (some hosts capture it even
	// when routed to a file). stdout stays reserved for protocol traffic.
	b.log = log.New(os.Stderr, "chunk-mcp ", log.LstdFlags|log.Lmsgprefix)
	b.logfPath = "stderr"
}

func (b *Bridge) Logf(format string, args ...any) {
	if b.log != nil {
		b.log.Printf(format, args...)
	}
}

func (b *Bridge) unboundf(format string, args ...any) {
	b.unboundWhy = fmt.Sprintf(format, args...)
}

// Bind attempts discovery and the handshake. Safe to call repeatedly; an
// already-bound bridge keeps its connection and reports success.
func (b *Bridge) Bind(ctx context.Context) error {
	b.ensureStore()
	b.mu.Lock()
	bound := b.client != nil
	st, root, wanted := b.st, b.repoRoot, b.opts.SessionID
	why := b.unboundWhy
	b.mu.Unlock()
	if bound {
		return nil
	}
	if st == nil {
		if why == "" {
			why = "store unavailable"
		}
		return fmt.Errorf("%s", why)
	}
	// An explicit session (flag or connect request) resolves straight from
	// the store: manual pairing exists precisely to cross directories.
	if wanted != "" {
		rows, fetchErr := st.FetchSessions("", "")
		if fetchErr != nil {
			return fmt.Errorf("store discovery failed: %w", fetchErr)
		}
		for _, row := range rows {
			if row.ID != wanted {
				continue
			}
			if !session.Live(row.Socket) {
				_ = st.PruneStale([]string{row.ID})
				return fmt.Errorf("unknown_session: %s is not live", wanted)
			}
			return b.attach(ctx, session.Candidate{Row: row})
		}
		return fmt.Errorf("unknown_session: no live session %s", wanted)
	}
	live, err := session.Discover(st, root)
	if err != nil {
		b.Logf("discover failed repo=%q: %v", root, err)
		return fmt.Errorf("store discovery failed: %w", err)
	}
	if root == "" {
		// Working directory is outside every repository: match sessions
		// whose repository root lies inside it, never by sole-session
		// guessing outside that subtree.
		subtree := ""
		if clean, err := filepath.Abs(b.opts.WorkingDir); err == nil {
			subtree = clean
		}
		kept := live[:0:0]
		for _, candidate := range live {
			if underRoot(candidate.Row.RepoRoot, subtree) {
				kept = append(kept, candidate)
			}
		}
		live = kept
	}
	if len(live) == 0 && root != "" {
		// Workspace-level review registered above this repository (e.g.
		// `chunk` run from a folder aggregating nested repos): an ancestor
		// registration still owns this repository's review.
		all, allErr := session.Discover(st, "")
		if allErr == nil {
			up := all[:0:0]
			for _, candidate := range all {
				if underRoot(root, candidate.Row.RepoRoot) {
					up = append(up, candidate)
				}
			}
			live = up
		}
	}
	b.Logf("discover repo=%q subtree=%q live=%d", root, b.opts.WorkingDir, len(live))
	candidate, err := session.Resolve(live, "")
	if err != nil {
		b.Logf("resolve: %v", err)
		return err
	}
	return b.attach(ctx, candidate)
}

func (b *Bridge) attach(ctx context.Context, candidate session.Candidate) error {
	client := session.NewClient(candidate.Row.Socket, os.Getpid())
	b.mu.Lock()
	harness := b.opts.Harness
	b.mu.Unlock()
	client.Harness = harness
	hand, err := client.Handshake(ctx)
	if err != nil {
		client.Close()
		if op, ok := session.AsOpError(err); ok && op.Kind == session.ErrSessionHeld {
			b.mu.Lock()
			changed := b.unboundWhy != "held by the review"
			b.unboundf("held by the review")
			b.mu.Unlock()
			if changed {
				b.Logf("handshake refused: session held by the review; an explicit connect resumes")
			}
			return fmt.Errorf("held by the review")
		}
		b.Logf("handshake %s (%s) failed: %v", candidate.Row.ID, candidate.Row.Socket, err)
		if op, ok := session.AsOpError(err); ok && op.Kind == session.ErrBuildMismatch {
			return fmt.Errorf("build mismatch: %s", op.Detail)
		}
		return fmt.Errorf("session %s vanished during bind: %w", candidate.Row.ID, err)
	}
	if b.bindProbe != nil {
		b.bindProbe()
	}
	b.mu.Lock()
	identified := b.opts.Harness != harness
	if identified {
		client.Harness = b.opts.Harness
	}
	b.client = client
	b.row = candidate.Row
	b.role = hand.Role
	b.epochSeen = client.Epoch()
	b.wakeCursor = time.Now().UTC().Format(time.RFC3339)
	b.unboundWhy = ""
	b.mu.Unlock()
	b.Logf("bound session=%s socket=%s role=%s epoch=%d", candidate.Row.ID, candidate.Row.Socket, hand.Role, hand.Epoch)
	b.heartbeat()
	if identified {
		// The host identified itself while this bind handshake was in flight,
		// so the session only knows the placeholder. Re-announce now that the
		// client is published, so the footer upgrades to the real harness.
		go b.reannounce(client)
	}
	// Every bound bridge keeps an event stream, read-only role included: it is
	// how a reader learns the writer slot freed, and a dropped stream is the
	// signal to re-discover. The stream outlives the call's context: it ends
	// with the client (Close cancels it), not with the bind attempt.
	go b.streamEvents(context.Background(), client)
	if b.opts.Announce {
		go b.announceBind(candidate.Row, hand)
	}
	return nil
}

// announceBind pushes the connect payload: repository, session, role,
// epoch, and the FULL list of edited files, so an agent that connects from
// any directory starts with the review's real scope. It rides the same
// exactly-once ledger as note wakes, keyed by the session id.
func (b *Bridge) announceBind(row store.SessionRow, hand session.HandshakeData) {
	repo := row.RepoRoot
	if base := filepath.Base(repo); base != "." && base != "/" {
		repo = base
	}
	b.mu.Lock()
	client := b.client
	b.mu.Unlock()
	var files []string
	epoch := hand.Epoch
	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if data, err := client.Export(ctx, false, false); err == nil {
			epoch = client.Epoch()
			if list, ok := data["files"].([]any); ok {
				for _, entry := range list {
					if file, ok := entry.(map[string]any); ok {
						if path, ok := file["path"].(string); ok {
							files = append(files, path)
						}
					}
				}
			}
		}
		cancel()
	}
	note := session.NoteView{
		ID:     "session:" + row.ID,
		File:   row.RepoRoot,
		Body:   fmt.Sprintf("chunk review connected: %s (session %s, role %s, epoch %d) — %d files: %s", repo, row.ID, hand.Role, epoch, len(files), strings.Join(files, ", ")),
		Author: "chunk",
		Epoch:  epoch,
		Files:  files,
	}
	b.mu.Lock()
	if b.delivered[note.ID] {
		b.mu.Unlock()
		return
	}
	b.delivered[note.ID] = true
	b.pending = append(b.pending, note)
	wake := b.onWake
	b.mu.Unlock()
	if wake != nil {
		wake()
	}
}

// Status reports the bind state for the bridge_status tool.
type Status struct {
	Bound    bool   `json:"bound"`
	Role     string `json:"role,omitempty"`
	Session  string `json:"session_id,omitempty"`
	Epoch    int    `json:"epoch"`
	Author   string `json:"author"`
	Reason   string `json:"reason,omitempty"`
	Harness  string `json:"harness,omitempty"`
	Log      string `json:"log,omitempty"`
	StoreErr string `json:"store_error,omitempty"`
}

func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client == nil {
		reason := b.unboundWhy
		if reason == "" {
			reason = "session_unbound"
		}
		return Status{Author: b.opts.Author, Reason: reason, Harness: b.opts.Harness, Log: b.logfPath, StoreErr: b.lastStoreErr}
	}
	return Status{Bound: true, Role: b.role, Session: b.row.ID, Epoch: b.epochSeen, Author: b.opts.Author, Harness: b.opts.Harness}
}

// BoundClient returns the live client plus the epoch to send with mutating
// operations, binding on demand. Store-only tools may skip it.
func (b *Bridge) BoundClient(ctx context.Context) (*session.Client, int, error) {
	if err := b.Bind(ctx); err != nil {
		return nil, 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client, b.epochSeen, nil
}

// NoteEpoch records the freshest epoch seen on a response.
func (b *Bridge) NoteEpoch() {
	b.mu.Lock()
	if b.client != nil {
		b.epochSeen = b.client.Epoch()
	}
	b.mu.Unlock()
}

func (b *Bridge) streamEvents(ctx context.Context, client *session.Client) {
	events, err := client.Events(ctx)
	if err != nil {
		b.Logf("event stream failed: %v", err)
		// A refused stream means the review cut this bridge: drop the bind so
		// the next discovery pass reports the held state instead of a live
		// subscription that only looks connected.
		if b.dropBind(client) {
			if op, ok := session.AsOpError(err); ok && op.Kind == session.ErrSessionHeld {
				b.mu.Lock()
				b.unboundf("held by the review")
				b.mu.Unlock()
			}
		}
		return
	}
	b.Logf("event stream open")
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-events:
			if !open {
				b.Logf("event stream closed")
				b.dropBind(client)
				return
			}
			b.HandleEvent(event)
		}
	}
}

// dropBind unbinds only while the ending stream still owns the current
// client, so a stale stream never tears down a bind that happened meanwhile.
func (b *Bridge) dropBind(client *session.Client) bool {
	b.mu.Lock()
	current := client != nil && b.client == client
	b.mu.Unlock()
	if !current {
		return false
	}
	b.markUnbound()
	return true
}

// HandleEvent evaluates one pushed event for wake dispatch. Only new
// commentary wakes the agent: deletions cancel any undelivered wake instead.
func (b *Bridge) HandleEvent(event session.Event) {
	if event.Kind == session.EventWriterReleased {
		b.mu.Lock()
		promote := b.client != nil && b.role == "reader"
		b.mu.Unlock()
		if promote {
			b.Logf("writer slot released; rebinding to promote")
			b.markUnbound()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = b.Bind(ctx)
			}()
		}
		return
	}
	if event.Kind != session.EventNoteChanged {
		return
	}
	action := "added"
	if event.Data != nil && event.Data["action"] != "" {
		action = event.Data["action"]
	}
	if action == "removed" {
		b.cancelWake(event.NoteID)
		return
	}
	if action != "added" {
		return
	}
	note := noteFromEvent(event)
	b.mu.Lock()
	dispatchable := b.dispatchableLocked(note)
	if dispatchable {
		b.delivered[note.ID] = true
		b.pending = append(b.pending, note)
	}
	b.mu.Unlock()
	if dispatchable && b.onWake != nil {
		b.onWake()
	}
}

// dispatchableLocked applies the wake filter: bound agent's own notes never
// wake, replies never wake independently, and each note wakes once.
func (b *Bridge) dispatchableLocked(note session.NoteView) bool {
	if note.ID == "" || b.delivered[note.ID] {
		return false
	}
	if note.ReplyTo != "" {
		return false
	}
	if note.Author == "" || note.Author == "user" {
		// human note: always dispatchable
		return true
	}
	return note.Author != b.opts.Author
}

// Dispatchable reports whether a stored note row would wake the agent.
func (b *Bridge) dispatchable(row store.NoteRow) bool {
	return row.ReplyTo == "" && (row.Author == "" || row.Author == "user" || row.Author != b.opts.Author)
}

// PendingWakes drains notes queued by pushes but not yet handed to the host.
func (b *Bridge) PendingWakes() []session.NoteView {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.pending
	b.pending = nil
	return out
}

// PollNotes returns notes newer than the bind cursor that neither push nor
// poll has delivered yet, marking them delivered.
func (b *Bridge) PollNotes(cursor string) ([]session.NoteView, error) {
	if !b.ensureStore() {
		return nil, fmt.Errorf("store unavailable")
	}
	b.mu.Lock()
	root := b.repoRoot
	if root == "" {
		root = b.row.RepoRoot
	}
	b.mu.Unlock()
	if root == "" {
		return nil, fmt.Errorf("store unavailable: no repository")
	}
	since := cursor
	b.mu.Lock()
	if since == "" {
		since = b.wakeCursor
	}
	b.mu.Unlock()
	rows, err := b.st.FetchNotesByRepo(root, since)
	if err != nil {
		return nil, err
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CreatedAt < rows[j].CreatedAt })
	var fresh []session.NoteView
	b.mu.Lock()
	for _, row := range rows {
		if !b.dispatchable(row) || b.delivered[row.ID] {
			continue
		}
		b.delivered[row.ID] = true
		fresh = append(fresh, noteFromRow(row))
	}
	b.mu.Unlock()
	return fresh, nil
}

// markUnbound drops the current client so the next call re-discovers; the
// delivered ledger survives so notes already woken are not replayed.
func (b *Bridge) markUnbound() {
	b.mu.Lock()
	if b.client != nil {
		b.client.Close()
	}
	b.client = nil
	b.role = ""
	b.unboundf("session closed; rediscovering")
	b.mu.Unlock()
	b.heartbeat()
	b.Logf("unbound, awaiting a live session")
}

// ResetIfStale drops a bound client whose socket stopped accepting
// connections (the review was closed and its row pruned).
func (b *Bridge) ResetIfStale() {
	b.mu.Lock()
	client, socket := b.client, store.SessionRow{}
	if client != nil {
		socket = b.row
	}
	b.mu.Unlock()
	if client != nil && !session.Live(socket.Socket) {
		b.markUnbound()
	}
}

// hasPendingWakes reports whether any wake still awaits delivery.
func (b *Bridge) hasPendingWakes() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending) > 0
}

// DeliveredCount exposes ledger size for status reporting.
func (b *Bridge) DeliveredCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.delivered)
}

// cancelWake drops a deleted note from the pending queue and the delivered
// ledger so neither push nor poll can wake the agent with it afterwards.
func (b *Bridge) cancelWake(noteID string) {
	if noteID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.pending[:0:0]
	for _, note := range b.pending {
		if note.ID != noteID {
			kept = append(kept, note)
		}
	}
	b.pending = kept
	delete(b.delivered, noteID)
}

// RequeueWake returns a note whose channel send failed to the pending list
// so the next flush or poll delivers it.
func (b *Bridge) RequeueWake(note session.NoteView) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.delivered, note.ID)
	b.pending = append(b.pending, note)
}

func (b *Bridge) statusSession() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.row.ID
}

// ListSessions answers the tool of the same name: live rows for the
// resolved repository, metadata only, with stale rows pruned en route.
func (b *Bridge) ListSessions(context.Context) ([]session.CandidateLite, error) {
	if !b.ensureStore() {
		return nil, fmt.Errorf("store unavailable")
	}
	live, err := session.Discover(b.st, b.repoRoot)
	if err != nil {
		return nil, err
	}
	out := make([]session.CandidateLite, 0, len(live))
	for _, candidate := range live {
		out = append(out, session.CandidateLite{ID: candidate.Row.ID, RepoRoot: candidate.Row.RepoRoot,
			SessionPath: candidate.Row.SessionPath, State: string(candidate.Row.State),
			Epoch: candidate.Row.Epoch, WriterPID: candidate.Row.WriterPID, Build: candidate.Row.Build})
	}
	return out, nil
}

// StoreNotes answers note listings straight from the store so the tool
// works while the bridge is unbound.
func (b *Bridge) StoreNotes(author, file string) ([]session.NoteView, error) {
	if !b.ensureStore() {
		return nil, fmt.Errorf("store unavailable")
	}
	b.mu.Lock()
	root := b.repoRoot
	if root == "" {
		root = b.row.RepoRoot
	}
	b.mu.Unlock()
	if root == "" {
		return nil, fmt.Errorf("store unavailable: no repository")
	}
	rows, err := b.st.FetchNotesByRepo(root, "")
	if err != nil {
		return nil, err
	}
	out := make([]session.NoteView, 0, len(rows))
	for _, row := range rows {
		if author != "" && row.Author != author {
			continue
		}
		if file != "" && row.FilePath != file {
			continue
		}
		out = append(out, noteFromRow(row))
	}
	return out, nil
}

func noteFromEvent(event session.Event) session.NoteView {
	out := session.NoteView{ID: event.NoteID, File: event.File, Epoch: event.Epoch}
	if event.Data != nil {
		out.Author = event.Data["author"]
		out.Body = event.Data["body"]
		out.Side = event.Data["side"]
		out.Start = atoi(event.Data["start_line"])
		out.EndLine = atoi(event.Data["end_line"])
		out.ReplyTo = event.Data["reply_to"]
		out.CreatedAt = event.Data["created_at"]
	}
	return out
}

func noteFromRow(row store.NoteRow) session.NoteView {
	return session.NoteView{
		ID: row.ID, File: row.FilePath, Side: string(row.Side),
		Start: row.StartLine, EndLine: row.EndLine, Body: row.Body,
		Author: row.Author, ReplyTo: row.ReplyTo, CreatedAt: row.CreatedAt,
	}
}

func atoi(text string) int {
	value := 0
	for _, character := range text {
		if character < '0' || character > '9' {
			return value
		}
		value = value*10 + int(character-'0')
	}
	return value
}
