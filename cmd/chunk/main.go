package main

import (
	"bytes"
	"github.com/hangarbay/chunk/internal/bridge"
	"github.com/hangarbay/chunk/internal/cli"
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/source"
	"github.com/hangarbay/chunk/internal/store"
	"github.com/hangarbay/chunk/internal/tui"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	session.Build = version
	invocation, err := cli.Parse(args, stderr)
	if err != nil {
		return err
	}
	switch {
	case invocation.ShowVersion:
		_, err := fmt.Fprintln(stdout, version)
		return err
	case invocation.ShowHelp:
		_, err := fmt.Fprintln(stdout, cli.Usage())
		return err
	case invocation.Command == "mcp":
		return bridge.Run(invocation.Rest, stderr)
	case invocation.Command == "session":
		return runSessionStatus(invocation.Rest, stdout, stderr)
	case invocation.Command != "":
		return runReview(invocation, stdout)
	case invocation.Patch:
		if invocation.Static {
			_, err := io.Copy(stdout, stdin)
			return err
		}
		patch, readErr := io.ReadAll(stdin)
		if readErr != nil {
			return fmt.Errorf("read patch input: %w", readErr)
		}
		return tui.Start(patch, invocation.NoDiff, nil, tui.ReviewTarget{})
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	// Session discovery matches the canonical git work-tree root, so
	// register under that regardless of which subdirectory the review
	// launched from; cwd stays the session_path and reload base.
	sessionRoot := cwd
	if repo, err := source.FindRepository(cwd); err == nil {
		sessionRoot = repo
	}
	options := source.Options{Staged: invocation.Staged, Unstaged: invocation.Unstaged, Nested: invocation.Nested, Paths: invocation.Paths}
	patch, err := source.LoadWorkspace(cwd, options)
	if err != nil {
		return err
	}
	if invocation.Static {
		_, err = io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff, func() ([]byte, error) { return source.LoadWorkspace(cwd, options) },
		tui.ReviewTarget{RepoRoot: sessionRoot, DiffKey: workspaceKey(invocation),
			SessionPath: cwd, ReloadFor: workspaceReload(cwd, options)})
}

// workspaceReload builds a replacement loader for reload_session commands on
// a working-tree review: empty keeps the current options; a pathspec or
// staged flag narrows the same source. Revision verbs are a different
// source and rejected here.
func workspaceReload(cwd string, base source.Options) func(session.ReloadCommand) (func() ([]byte, error), error) {
	return func(command session.ReloadCommand) (func() ([]byte, error), error) {
		if command.Verb != "" && command.Verb != "diff" {
			return nil, fmt.Errorf("a working-tree review reloads as diff only, not %q", command.Verb)
		}
		if command.Ref != "" {
			return nil, fmt.Errorf("a working-tree review takes no revision; use chunk show for that review")
		}
		options := base
		if command.Pathspec != "" {
			options.Paths = command.Pathspec
		}
		return func() ([]byte, error) { return source.LoadWorkspace(cwd, options) }, nil
	}
}

func workspaceKey(invocation cli.Invocation) string {
	key := "diff"
	if invocation.Staged {
		key += " --staged"
	}
	if invocation.Paths != "" {
		key += " -- " + invocation.Paths
	}
	return key
}

func reviewKey(invocation cli.Invocation) string {
	parts := append([]string{invocation.Command}, invocation.Revisions...)
	if len(invocation.Pathspecs) > 0 {
		parts = append(append(parts, "--"), invocation.Pathspecs...)
	}
	return strings.Join(parts, " ")
}

// reviewReload rebuilds a git review source for a control-plane reload of a
// revision-targeted review, re-aggregating discovered repositories from cwd.
func reviewReload(cwd, defaultVerb string) func(session.ReloadCommand) (func() ([]byte, error), error) {
	return func(command session.ReloadCommand) (func() ([]byte, error), error) {
		verb := command.Verb
		if verb == "" {
			verb = defaultVerb
		}
		if verb != "diff" && verb != "show" {
			return nil, fmt.Errorf("reload verb must be diff or show, got %q", verb)
		}
		if command.Source != "" && command.Source != "git" {
			return nil, fmt.Errorf("reload source must be git, got %q", command.Source)
		}
		request := source.Request{Command: verb, Revisions: strings.Fields(command.Ref), Pathspecs: strings.Fields(command.Pathspec)}
		if request.Command == "show" && len(request.Revisions) == 0 {
			request.Revisions = []string{"HEAD"}
		}
		return func() ([]byte, error) { return source.ReviewWorkspace(cwd, request) }, nil
	}
}

func runReview(invocation cli.Invocation, stdout io.Writer) error {
	if invocation.HelpCommand != "" {
		_, err := io.WriteString(stdout, cli.SubcommandUsage(invocation.HelpCommand))
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	var load func() ([]byte, error)
	sessionRoot := cwd
	if repo, findErr := source.FindRepository(cwd); findErr == nil {
		sessionRoot = repo
	}
	target := tui.ReviewTarget{RepoRoot: sessionRoot, DiffKey: workspaceKey(invocation), SessionPath: cwd, ReloadFor: workspaceReload(cwd, source.Options{Staged: invocation.Staged, Unstaged: invocation.Unstaged, Nested: invocation.Nested, Paths: invocation.Paths})}
	if invocation.Command == "diff" && len(invocation.Revisions) == 0 {
		options := source.Options{Staged: invocation.Staged, Nested: invocation.Nested}
		load = func() ([]byte, error) { return source.LoadWorkspace(cwd, options) }
	} else {
		request := source.Request{Command: invocation.Command, Revisions: invocation.Revisions, Pathspecs: invocation.Pathspecs, Staged: invocation.Staged}
		load = func() ([]byte, error) { return source.ReviewWorkspace(cwd, request) }
		target = tui.ReviewTarget{RepoRoot: sessionRoot, DiffKey: reviewKey(invocation), SessionPath: cwd,
			ReloadFor: reviewReload(cwd, invocation.Command)}
	}
	patch, err := load()
	if err != nil {
		if errors.Is(err, source.ErrNoRepository) {
			return fmt.Errorf("chunk %s needs a Git repository: %w", invocation.Command, err)
		}
		return err
	}
	if invocation.Static {
		_, err := io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff, load, target)
}

// runSessionStatus reports the chunk.db lifecycle view: live review
// sessions with their writer state, and every registered MCP bridge with
// the session it connected to (or waiting).
func runSessionStatus(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("chunk session", flag.ContinueOnError)
	flags.SetOutput(stderr)
	jsonOut := flags.Bool("json", false, "versioned JSON output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	verb := flags.Arg(0)
	if verb == "connect" || verb == "disconnect" {
		return runSessionLink(verb, flags.Args()[1:], stdout, stderr)
	}
	if verb != "" && verb != "list" {
		return fmt.Errorf("unknown session subcommand: %s", verb)
	}
	st, err := store.Open("", store.Options{})
	if err != nil {
		return fmt.Errorf("open session store: %w", err)
	}
	defer st.Close()
	sessions, err := st.FetchSessions("", "")
	if err != nil {
		return err
	}
	type sessionView struct {
		ID       string `json:"id"`
		RepoRoot string `json:"repo_root"`
		State    string `json:"state"`
		Epoch    int    `json:"epoch"`
		Writer   int    `json:"writer_pid,omitempty"`
		Live     bool   `json:"live"`
	}
	type bridgeView struct {
		ID      string `json:"id"`
		PID     int    `json:"pid"`
		CWD     string `json:"cwd"`
		Author  string `json:"author"`
		BoundTo string `json:"bound_to,omitempty"`
		Waiting bool   `json:"waiting"`
	}
	var liveSessions []sessionView
	var dead []string
	for _, row := range sessions {
		alive := chunkLive(row.Socket)
		if !alive {
			dead = append(dead, row.ID)
			continue
		}
		liveSessions = append(liveSessions, sessionView{ID: row.ID, RepoRoot: row.RepoRoot,
			State: string(row.State), Epoch: row.Epoch, Writer: row.WriterPID, Live: true})
	}
	if len(dead) > 0 {
		_ = st.PruneStale(dead)
	}
	bridges, err := st.FetchLiveBridges(8 * time.Second)
	if err != nil {
		return err
	}
	var bridgeViews []bridgeView
	for _, row := range bridges {
		bridgeViews = append(bridgeViews, bridgeView{ID: row.ID, PID: row.PID, CWD: row.CWD,
			Author: row.Author, BoundTo: row.BoundTo, Waiting: row.BoundTo == ""})
	}
	if *jsonOut {
		payload := map[string]any{"version": 1, "sessions": liveSessions, "bridges": bridgeViews}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	fmt.Fprintf(stdout, "sessions (%d live):\n", len(liveSessions))
	for _, s := range liveSessions {
		writer := "no agent"
		if s.Writer != 0 {
			writer = fmt.Sprintf("writer pid %d", s.Writer)
		}
		fmt.Fprintf(stdout, "  %s  %s  epoch %d  %s\n", s.ID[:8], s.RepoRoot, s.Epoch, writer)
	}
	fmt.Fprintf(stdout, "mcp bridges (%d live):\n", len(bridgeViews))
	for _, b := range bridgeViews {
		state := "waiting — run `chunk` in a review or press a in the TUI to connect"
		if b.BoundTo != "" {
			state = "connected to session " + b.BoundTo[:min(8, len(b.BoundTo))]
		}
		fmt.Fprintf(stdout, "  pid %d  %s  author %s  %s\n", b.PID, b.CWD, b.Author, state)
	}
	return nil
}

func chunkLive(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// runSessionLink writes a connect (bind) request from the command line, and
// for disconnect severs the named bridge directly through the live session,
// so a session in any directory can be paired with or released from a bridge
// without the TUI.
func runSessionLink(verb string, args []string, stdout, stderr io.Writer) error {
	bridgeID := ""
	all := false
	if len(args) > 0 && args[0] == "--all" {
		all = true
		args = args[1:]
	}
	if len(args) > 0 {
		bridgeID = args[0]
	}
	if bridgeID == "" && !all {
		return fmt.Errorf("usage: chunk session %s [--all | <bridge-id>]", verb)
	}
	st, err := store.Open("", store.Options{})
	if err != nil {
		return fmt.Errorf("open session store: %w", err)
	}
	defer st.Close()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	sessionRoot := cwd
	if repo, err := source.FindRepository(cwd); err == nil {
		sessionRoot = repo
	}
	live, err := session.ListLive(st, sessionRoot, cwd)
	if err != nil {
		return err
	}
	if len(live) != 1 {
		return fmt.Errorf("expected exactly one live session for this directory, found %d", len(live))
	}
	sessionID := live[0]
	rows, err := st.FetchLiveBridges(8 * time.Second)
	if err != nil {
		return err
	}
	var targets []store.BridgeRow
	if all {
		for _, bridge := range rows {
			if verb == "disconnect" && bridge.BoundTo != sessionID {
				continue
			}
			targets = append(targets, bridge)
		}
	} else {
		for _, bridge := range rows {
			if bridge.ID == bridgeID || strings.HasPrefix(bridge.ID, bridgeID) {
				targets = append(targets, bridge)
			}
		}
		if len(targets) != 1 {
			return fmt.Errorf("no single live bridge matches %q", bridgeID)
		}
	}
	if verb == "connect" {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, bridge := range targets {
			req := store.BindRequest{BridgeID: bridge.ID, SessionID: sessionID, CreatedAt: now}
			if err := st.PutBindRequest(req); err != nil {
				return fmt.Errorf("connect %s: %w", bridge.ID, err)
			}
			fmt.Fprintf(stdout, "connect request sent to bridge %s\n", bridge.ID)
		}
		return nil
	}
	// Disconnecting is enforced by the live session: sever the bridge's
	// connections directly and clear its presence, with no stored request.
	sessions, err := st.FetchSessions("", "")
	if err != nil {
		return err
	}
	socket := ""
	for _, row := range sessions {
		if row.ID == sessionID {
			socket = row.Socket
		}
	}
	if socket == "" {
		return fmt.Errorf("session %s has no socket", sessionID)
	}
	if conn, err := net.Dial("unix", socket); err != nil {
		// the owning TUI is gone; there is nothing to sever, so just stop
		// listing the bridges as connected to this dead session
		for _, bridge := range targets {
			_ = st.ClearBridgeBinding(bridge.ID)
		}
		fmt.Fprintf(stdout, "session %s is not live; cleared bridge presence\n", sessionID)
		return nil
	} else {
		_ = conn.Close()
	}
	client := session.NewClient(socket, os.Getpid())
	defer client.Close()
	for _, bridge := range targets {
		if err := client.RevokeBridge(context.Background(), bridge.PID); err != nil {
			return fmt.Errorf("disconnect %s: %w", bridge.ID, err)
		}
		_ = st.ClearBridgeBinding(bridge.ID)
		fmt.Fprintf(stdout, "disconnected bridge %s (pid %d)\n", bridge.ID, bridge.PID)
	}
	return nil
}
