# chunk

<p align="center">
  <img src="assets/chunk.svg" alt="chunk logo" width="450">
  <br />
  <em>Terminal code review where you and your agent work the same diff.</em>
</p>

<p align="center">
  <a href="https://chunk.hbay.dev"><img src="https://img.shields.io/badge/site-chunk.hbay.dev-89b4fa" alt="Landing page"></a>
  <a href="https://github.com/hangarbay/chunk/releases"><img src="https://img.shields.io/github/v/release/hangarbay/chunk" alt="Latest release"></a>
  <a href="https://github.com/hangarbay/chunk/actions/workflows/ci.yml"><img src="https://github.com/hangarbay/chunk/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/hangarbay/chunk" alt="License: MIT"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/hangarbay/chunk" alt="Go version"></a>
  <a href="https://github.com/hangarbay/homebrew.repo"><img src="https://img.shields.io/badge/homebrew-hangarbay%2Fhomebrew.repo-orange" alt="Homebrew tap"></a>
</p>

<p align="center">
  <a href="assets/demo.gif"><img src="assets/demo.gif" alt="Crush writing a Hello World program in the left pane while chunk reviews the new file in the right pane" width="900"></a>
</p>

Chunk turns any Git diff into a live, line-addressable review surface in the
terminal. One binary does everything: the interactive TUI, the CLI, and the
MCP bridge mode that agents such as
[Crush](https://github.com/charmbracelet/crush) and Claude Code use to read
and act on reviews — reply to your notes, navigate, paint marks, and chat.

Full documentation, including install options, the MCP tool surface, and the
architecture, lives at [chunk.hbay.dev/docs](https://chunk.hbay.dev/docs).

## Use case

- **Review diffs interactively.** Working-tree changes, staged changes, two
  revisions, the last commit, or a patch from stdin; select lines and press
  `c` to comment.
- **Comments survive the session.** Notes persist in `~/.chunk/chunk.db`
  keyed by repository + diff and reload on the next launch.
- **Wire an agent into the same review.** The agent wakes when you save a
  comment, reads the note, acts, and replies in the thread.
- **No daemon to run.** One binary is the TUI, the CLI, and the bridge; the
  only cross-process state is the SQLite store.

## Installation

Homebrew (macOS and Linux):

```bash
brew tap hangarbay/homebrew.repo https://github.com/hangarbay/homebrew.repo.git
brew install hangarbay/homebrew.repo/chunk
```

Yum / DNF (Fedora, RHEL, Rocky, AlmaLinux):

```bash
sudo tee /etc/yum.repos.d/hangarbay.repo <<'EOF'
[hangarbay]
name=HangarBay
baseurl=https://hangarbay.github.io/rpm.repo/
enabled=1
gpgcheck=0
EOF
sudo dnf install chunk
```

Go:

```bash
go install github.com/hangarbay/chunk/cmd/chunk@latest
```

From source (Go >= 1.27.3):

```bash
make release            # tests, then builds dist/chunk
```

On machines where the pinned toolchain download is blocked, build with
`GOTOOLCHAIN=go1.27.5 make release`.

## How it works

The core loop is a round-trip between you and the agent, with chunk carrying
the comments in both directions:

```
   ┌────────────┐    1. comment on a diff line (press c)    ┌────────────────────┐
   │   human    │ ─────────────────────────────────────────▶│  chunk TUI review  │
   │  terminal  │ ◀─────────────────────────────────────────│  live session      │
   └────────────┘    4. reply lands in the same thread      └─────────┬──────────┘
                                                                      │ 2. note saved
                                                                      │    to chunk.db
                                                                      ▼
                                                            ┌────────────────────┐
                                                            │  chunk mcp bridge  │
                                                            └─────────┬──────────┘
                                              3. wake with note id,    │
                                                 file + line range    │ (MCP over stdio)
                                                                      ▼
                                                            ┌────────────────────┐
                                                            │   agent (crush)    │
                                                            │  reads the review, │
                                                            │  edits the code,   │
                                                            │  add_note reply    │
                                                            └────────────────────┘
```

Underneath that loop there is no central daemon. Cross-process state lives in
one SQLite database per user (`~/.chunk/chunk.db`), and each live review
serves its own private HTTP API on a `0600` unix socket under `~/.chunk/run/`:

```
   ┌──────────────────────────┐         ┌──────────────────────────┐
   │     agent host           │         │   chunk (TUI review)     │
   │   Crush / Claude Code    │         │   session e2c4ecaa       │
   └────────────┬─────────────┘         │   writer slot: ● agent   │
                │ MCP over stdio        └────────────┬─────────────┘
                │ one tool per session op            │ HTTP over 0600
                ▼                                    │ unix socket
   ┌──────────────────────────┐                       ▼
   │     chunk mcp bridge     │          ┌──────────────────────────┐
   │  discovers by repo root  │──write──▶│  ~/.chunk/run/*.sock     │
   │  heartbeat every 2s      │          └────────────┬─────────────┘
   └──────┬─────────────┬─────┘                       │
          │             │                             │
          ▼             ▼                             ▼
   ┌────────────────────────────────────────────────────────────┐
   │                  ~/.chunk/chunk.db                         │
   │   sessions · bridges · bind_requests · notes (per repo)    │
   └────────────────────────────────────────────────────────────┘
```

## Review a diff

```bash
chunk                     # working-tree changes, interactive review
chunk diff --staged       # staged changes
chunk diff HEAD~2 HEAD    # between two revisions
chunk show                # last commit (HEAD by default)
chunk --patch < patch     # review a patch from stdin
chunk --static            # print the patch, no TUI
```

In the review: scroll with arrows/j/k, click or drag to select lines, press
`c` to comment, `r` to refresh, `/` for preferences, `q` to quit. Comments
persist in `~/.chunk/chunk.db` keyed by repository + diff and reload on the
next launch. The review never re-reads its own source while it is open; press
`r` to pick up a diff your agent just generated (or let a connected bridge
call `reload_session`).

## Connect an agent (MCP)

`chunk mcp` is the bridge mode: it speaks the Model Context Protocol over
stdio and gives the agent one tool per session operation — list sessions,
get context, export the review, navigate, reload, add/reply/remove/clear
notes, apply batches, paint marks, and chat.

Register it in your agent host. For Crush, run:

```bash
mcp add chunk --type stdio --command /absolute/path/to/dist/chunk --args mcp --channel true
```

The bridge learns which harness is calling from the MCP `initialize`
handshake itself (`clientInfo.name` — Crush and Claude Code both identify
themselves there), so the review footer shows `chunk → crush` as soon as
the host initializes. Nothing needs configuring; `--args mcp --harness
myhost` (or `CHUNK_HARNESS`) exists only as an override for hosts that
misreport themselves.

`--channel true` opts the server in as a channel on the Crush side; the
bridge itself always supports channel pushes and safely ignores the flag if
it is forwarded. Without channel mode, use the `poll_comments` tool.

Flags accepted by `chunk mcp` (append them to `--args`):

| flag | purpose |
|---|---|
| `--session <id>` | pin an explicit session id instead of the directory match |
| `--repo <path>` | match this repository root instead of the working directory |
| `--author <name>` | author identity for agent notes and the self-wake filter |
| `--store <path>` | override the session store path |
| `--log <path>` | override the bridge log file |

### Auto-pairing and manual connect

Pairing is automatic in both directions: each `chunk mcp` bridge looks for a
live review in its Git work-tree root, and an open review scans for waiting
bridges inside its repository every couple of seconds. While no agent is
connected, the review binds the newest one it finds, so an agent started
anywhere in the reviewed repository connects with no keystrokes at all.

An automatic pass never overrides a decision you made in the review: a bridge
you disconnect here is left disconnected, a bridge already bound to another
review is not pulled away, and a bridge that never picks up its bind request
is left alone after a few tries.

If nothing pairs (the agent runs in a different directory, or two reviews
share one repository), press `a`: the picker lists every live `chunk mcp`
bridge with its author, working directory, pid, and heartbeat age. Selecting
one sends a bind request that the bridge picks up within a couple of seconds
and connects to this review regardless of directories. `Auto-pair agent` in
the preferences pane (`/`) turns the automatic pass off. A review never
reloads its diff on its own: when the working tree changes, press `r` to
refresh it (or let a connected bridge reload the session).

### Bridge lifecycle

Every `chunk mcp` process registers itself in `chunk.db` the moment it
starts — no session or directory match required. Its presence row carries a
heartbeat (`seen_at`) and its bind state (`bound_to`: empty = started and
waiting, set = connected to that session). Inspect it any time:

```bash
chunk session list          # human table
chunk session list --json   # versioned machine-readable
```

```
sessions (1 live):
  e2c4ecaa  ~/work/repo  epoch 0  writer pid 97990
mcp bridges (2 live):
  pid 97990  ~/work/repo    author agent   connected to session e2c4ecaa
  pid 98102  ~/elsewhere    author claude  waiting — press a in the TUI to connect
```

Waiting bridges are exactly the "MCP servers that are not connected." A
waiting bridge binds automatically when its directory rules match a session,
or the moment you pick it in the TUI's `a` picker (bind request), whatever
directory it lives in.

### How binding works

There is no daemon. Cross-process state lives in `~/.chunk/chunk.db`; each
live TUI serves its own private HTTP API on a 0600 unix socket under
`~/.chunk/run/`. The bridge discovers sessions by exact Git work-tree root of
its working directory, probes sockets to prune dead rows, and starts even
with no review open — it binds the moment one appears. The first bridge to
bind gets the writer slot; later bridges for the same review are read-only
(`claim_held`). The TUI footer shows `● agent` while a bridge holds the slot
and `○ agent` while bridges are connected without it.

### Comment wakes

Every connect is silent — automatic, picker-initiated, or after a host
restart. The bind only updates the store, the `chunk → <harness>` footer
chip, and bridge status; it never opens or prompts an agent chat. The woken
agent pulls whatever scope it needs (`export_review` lists every edited
file) when a real comment arrives. The agent is
woken when a human saves a comment — the bridge pushes
`notifications/claude/channel` carrying the note id, file, line range,
author, and epoch, and the wake text itself tells the agent how to answer:
`add_note` with `reply_to` set to the note id, or `post_chat`. A chat-only
reply never reaches the review, so the instruction rides in the message body
rather than only in metadata. Hosts without channel support use the
`poll_comments` tool for the same feed, whose tool description carries the
same reply path. The agent's own notes never wake it, replies fold
into their parent wake, and every follow-up action flows back through the
bridge tools. To also announce each bind (one line naming repo, session,
role, epoch), set an environment value on the server:

```bash
mcp add chunk --type stdio --command /absolute/path/to/dist/chunk --args mcp --channel true --env CHUNK_ANNOUNCE 1
```

Pairing works from any directory in any order:

```bash
chunk session list                     # sessions + bridges, waiting/connected
chunk session connect <bridge-id>      # pin a bridge to this directory's session
chunk session disconnect <bridge-id>   # sever it now; re-binding waits for a connect
chunk session disconnect --all         # release everything bound here
```

In the TUI, `a` opens the same picker: Enter connects a waiting bridge, and
Enter on the bridge already connected here disconnects it. Disconnects are
enforced by the live session itself, not by stored requests: the bridge's
connections close, its writer slot releases, and its handshakes are refused
until it is connected again or the review ends.

## Contributing

Issues and pull requests are welcome. Behavior is specified before it is
implemented: the ASCII-lang specs live in [`ascii/`](ascii/) and must be
updated alongside any behavior change, then validated with
`ascii validate ascii` (or `make validate`). Before sending a change:

```bash
make test      # go test ./...
make vet       # go vet ./...
make validate  # ascii validate ascii
```

Run `make integTest` from a normal terminal for the steep-driven end-to-end
suite; it needs a PTY and skips inside agent shells.

## Release

Tagged releases publish binaries, a Homebrew formula, and an RPM. The process
is documented in [`RELEASE.md`](RELEASE.md).

## License

MIT. See [`LICENSE`](LICENSE) — use it, fork it, ship it, sell it; just keep
the copyright notice and license text with copies of the software.

