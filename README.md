# chunk

Chunk lets you review Git diffs in the terminal and comment on them line by
line. One binary does everything: the interactive TUI, the CLI, and the MCP
bridge mode that agents such as [Crush](https://github.com/charmbracelet/crush)
use to read and act on reviews.

## Install

```bash
cd tui
make release            # tests, then builds dist/chunk
```

Go >= 1.27.3 required. On machines where the pinned toolchain download is
blocked, build with `GOTOOLCHAIN=go1.27.5 make release`.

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
next launch.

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

### Manual connect

If the automatic directory match doesn't pair your processes, press `a` in
the review: the picker lists every live `chunk mcp` bridge with its author,
working directory, pid, and heartbeat age. Selecting one sends a bind
request that the bridge picks up within a couple of seconds and connects to
this review regardless of directories.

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
