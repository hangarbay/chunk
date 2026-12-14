package bridge

import (
	"context"
	"flag"
	"io"
	"os"
	"strings"
	"time"
)

const usage = `chunk mcp bridges one agent chat to the live chunk review session.

Usage:
  chunk mcp [--session <id>] [--repo <path>] [--author <name>] [--store <path>] [--log <path>]
  env CHUNK_ANNOUNCE=1 announces each bind to the chat; binds are silent by default.

Sessions are discovered from the chunk session store by exact git work-tree
root of the process working directory (or --repo). An explicit --session wins
over the directory match. stdout carries MCP protocol traffic only.
`

// Run is the `chunk mcp` entry point: it keeps stdio serving even while no
// matching session exists, retrying discovery at bounded intervals.
func Run(args []string, stderr io.Writer) error {
	opts, help, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}
	if help {
		_, err := io.WriteString(stderr, usage)
		return err
	}
	b := New(opts)
	tools := NewTools(b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.monitor(ctx, 2*time.Second)
	defer b.Close()
	return tools.ServeStdio(ctx)
}

func parseFlags(args []string, stderr io.Writer) (Options, bool, error) {
	flags := flag.NewFlagSet("chunk mcp", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sessionID := flags.String("session", os.Getenv("CHUNK_SESSION"), "explicit session id; defaults to the working-directory match")
	repo := flags.String("repo", "", "repository root to match exactly instead of discovering from cwd")
	author := flags.String("author", envOr("CHUNK_AGENT", "agent"), "author identity this bridge writes notes under; also the self-wake filter")
	storePath := flags.String("store", "", "override the session store path")
	logPath := flags.String("log", "", "override the bridge log file")
	harness := flags.String("harness", "", "override the agent host name; by default the host identifies itself at MCP initialize")
	help := flags.Bool("help", false, "show help")
	// Hosts may pass their own channel opt-in through to the server args
	// (e.g. `mcp add chunk --args mcp --channel true` in crushrc). Channel
	// support is always on for this bridge, so these are accepted and
	// ignored rather than crashing startup.
	_ = flags.Bool("channel", false, "accepted for agent host compatibility; channel support is always on")
	_ = flags.String("channel-reply", "", "accepted for agent host compatibility; ignored")
	if err := flags.Parse(args); err != nil {
		return Options{}, false, err
	}
	harnessValue := *harness
	explicit := harnessValue != ""
	if env := os.Getenv("CHUNK_HARNESS"); !explicit && env != "" {
		harnessValue = env
		explicit = true
	}
	return Options{
		SessionID: *sessionID, RepoRoot: *repo, Author: *author,
		StorePath: *storePath, LogPath: *logPath,
		Harness: harnessValue, HarnessExplicit: explicit,
		Announce: envBool("CHUNK_ANNOUNCE"),
	}, *help, nil
}

// envBool accepts 1/true/yes, case-insensitive.
func envBool(key string) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch value {
	case "1", "true", "yes":
		return true
	}
	return false
}

// monitor keeps the bridge glued to a live session in its repository in
// either launch order: while unbound it retries discovery at the interval,
// and while bound it resets the client the moment the session's socket
// stops answering so the next tool call (or the next tick) rebinds.
func (b *Bridge) monitor(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		b.heartbeat()
		b.ApplyBindRequest()
		b.ResetIfStale()
		_ = b.Bind(ctx)
		if b.hasPendingWakes() && b.onWake != nil {
			b.onWake()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
