package bridge

import (
	"github.com/hangarbay/chunk/internal/session"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Tools adapts one Bridge to the MCP server surface: one tool per
// SessionControlApi operation plus the wake tools.
type Tools struct {
	bridge *Bridge
	mcp    *server.MCPServer

	mu        sync.Mutex
	clients   map[string]bool
	delivered map[string]map[string]bool
}

// NewTools registers every tool and the claude/channel capability hook.
func NewTools(b *Bridge) *Tools {
	t := &Tools{bridge: b, clients: map[string]bool{}, delivered: map[string]map[string]bool{}}
	b.onWake = t.FlushWakes
	hooks := &server.Hooks{}
	hooks.AddAfterInitialize(func(_ context.Context, _ any, req *mcpgo.InitializeRequest, res *mcpgo.InitializeResult) {
		if res.Capabilities.Experimental == nil {
			res.Capabilities.Experimental = map[string]any{}
		}
		res.Capabilities.Experimental["claude/channel"] = map[string]any{}
		if req != nil {
			// The MCP client declares who it is: crush, claude-code, ...
			t.bridge.NoteHarness(req.Params.ClientInfo.Name)
		}
	})
	hooks.AddOnRegisterSession(func(_ context.Context, sess server.ClientSession) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.clients[sess.SessionID()] = true
		t.delivered[sess.SessionID()] = map[string]bool{}
	})
	hooks.AddOnUnregisterSession(func(_ context.Context, sess server.ClientSession) {
		t.mu.Lock()
		defer t.mu.Unlock()
		delete(t.clients, sess.SessionID())
		delete(t.delivered, sess.SessionID())
	})
	mcpServer := server.NewMCPServer("chunk", session.Build,
		server.WithToolCapabilities(false), server.WithHooks(hooks), server.WithRecovery())
	t.mcp = mcpServer
	t.register()
	return t
}

func (t *Tools) MCP() *server.MCPServer { return t.mcp }

// ServeStdio runs the bridge to completion over standard input/output.
// Stdout carries protocol traffic only; the bridge logs to its file.
func (t *Tools) ServeStdio(ctx context.Context) error {
	stdio := server.NewStdioServer(t.mcp)
	return stdio.Listen(ctx, os.Stdin, os.Stdout)
}

// --- tool registration ---

func (t *Tools) register() {
	add := func(tool mcpgo.Tool, handler func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error)) {
		t.mcp.AddTool(tool, handler)
	}
	add(mcpgo.NewTool("list_sessions", mcpgo.WithDescription("List live chunk sessions for the bridge repository without exposing review content.")), t.listSessions)
	add(mcpgo.NewTool("bridge_status", mcpgo.WithDescription("Report bind state: session id, role, epoch, and the unbind reason while unbound.")), t.status)
	add(mcpgo.NewTool("get_context", mcpgo.WithDescription("Current focus, layout, and counts of the bound review.")), t.getContext)
	add(mcpgo.NewTool("export_review",
		mcpgo.WithDescription("File and hunk structure of the review; patch text and notes only when explicitly requested."),
		mcpgo.WithBoolean("include_patch"), mcpgo.WithBoolean("include_notes")), t.exportReview)
	add(mcpgo.NewTool("navigate",
		mcpgo.WithDescription("Move the review view: file with one of hunk/old_line/new_line, or note text, or relative +n/-n/top/bottom."),
		mcpgo.WithString("file"), mcpgo.WithNumber("hunk"), mcpgo.WithNumber("old_line"),
		mcpgo.WithNumber("new_line"), mcpgo.WithString("note"), mcpgo.WithString("relative")), t.navigate)
	add(mcpgo.NewTool("reload_session",
		mcpgo.WithDescription("Refresh the review, or replace its source (verb diff|show) when the selector permits."),
		mcpgo.WithString("verb"), mcpgo.WithString("ref"), mcpgo.WithString("pathspec"), mcpgo.WithString("source")), t.reload)
	add(mcpgo.NewTool("add_note",
		mcpgo.WithDescription("Anchor one review note to file, side (old|new), and 1-based line range."),
		mcpgo.WithString("file", mcpgo.Required()), mcpgo.WithString("side"),
		mcpgo.WithNumber("start_line", mcpgo.Required()), mcpgo.WithNumber("end_line"),
		mcpgo.WithString("body", mcpgo.Required()), mcpgo.WithString("author"), mcpgo.WithString("reply_to")), t.addNote)
	add(mcpgo.NewTool("apply_notes",
		mcpgo.WithDescription("Apply a batch of {note:{file,side,start_line,end_line,reply_to}, body, author} atomically."),
		mcpgo.WithObject("batch", mcpgo.Required())), t.applyNotes)
	add(mcpgo.NewTool("list_notes",
		mcpgo.WithDescription("Review notes from the store; works with no live session."),
		mcpgo.WithString("author"), mcpgo.WithString("file")), t.listNotes)
	add(mcpgo.NewTool("remove_note",
		mcpgo.WithDescription("Remove one note and its replies."),
		mcpgo.WithString("id", mcpgo.Required())), t.removeNote)
	add(mcpgo.NewTool("clear_notes",
		mcpgo.WithDescription("Remove notes; confirm must be true or nothing changes."),
		mcpgo.WithString("file"), mcpgo.WithBoolean("include_user"), mcpgo.WithBoolean("confirm", mcpgo.Required())), t.clearNotes)
	add(mcpgo.NewTool("add_mark",
		mcpgo.WithDescription("Paint a visual-only rune-offset range on one line; tones: match, info, warning, error, dim."),
		mcpgo.WithString("file", mcpgo.Required()), mcpgo.WithString("side"), mcpgo.WithNumber("line", mcpgo.Required()),
		mcpgo.WithNumber("start", mcpgo.Required()), mcpgo.WithNumber("end", mcpgo.Required()), mcpgo.WithString("tone")), t.addMark)
	add(mcpgo.NewTool("clear_marks",
		mcpgo.WithDescription("Remove all marks or those on one file."),
		mcpgo.WithString("file")), t.clearMarks)
	add(mcpgo.NewTool("post_chat",
		mcpgo.WithDescription("Send an ephemeral chat line to the review footer; not a persisted note."),
		mcpgo.WithString("text", mcpgo.Required()), mcpgo.WithString("author")), t.postChat)
	add(mcpgo.NewTool("poll_comments",
		mcpgo.WithDescription("Return notes that have not woken this agent yet (push-free hosts, and redelivery after failed sends). Answer each returned comment through the chunk tools: add_note with reply_to set to the note id, or post_chat; a chat-only answer never reaches the reviewer."),
		mcpgo.WithString("cursor")), t.pollComments)
}

// --- tool handlers ---

func (t *Tools) listSessions(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	rows, err := t.bridge.ListSessions(ctx)
	return result(rows, err)
}

func (t *Tools) status(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	return result(t.bridge.Status(), nil)
}

func (t *Tools) getContext(ctx context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, err := t.bind(ctx)
	if err != nil {
		return result(nil, err)
	}
	data, err := client.Context(ctx)
	return result(data, t.keep(ctx, err))
}

func (t *Tools) exportReview(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, err := t.bind(ctx)
	if err != nil {
		return result(nil, err)
	}
	data, err := client.Export(ctx, req.GetBool("include_patch", false), req.GetBool("include_notes", false))
	return result(data, t.keep(ctx, err))
}

func (t *Tools) navigate(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	target := session.NavigateTarget{
		File:     req.GetString("file", ""),
		Hunk:     int(req.GetFloat("hunk", 0)),
		OldLine:  int(req.GetFloat("old_line", 0)),
		NewLine:  int(req.GetFloat("new_line", 0)),
		Note:     req.GetString("note", ""),
		Relative: req.GetString("relative", ""),
	}
	return result(map[string]any{"ok": true}, t.keep(ctx, client.Navigate(ctx, target, epoch)))
}

func (t *Tools) reload(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	command := session.ReloadCommand{
		Verb:     req.GetString("verb", ""),
		Ref:      req.GetString("ref", ""),
		Pathspec: req.GetString("pathspec", ""),
		Source:   req.GetString("source", ""),
	}
	return result(map[string]any{"ok": true}, t.keep(ctx, client.Reload(ctx, command, epoch)))
}

func (t *Tools) addNote(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	handle := session.NoteHandle{
		File:    req.GetString("file", ""),
		Side:    req.GetString("side", "new"),
		Start:   int(req.GetFloat("start_line", 0)),
		End:     int(req.GetFloat("end_line", 0)),
		ReplyTo: req.GetString("reply_to", ""),
	}
	author := req.GetString("author", t.bridge.opts.Author)
	data, err := client.AddNote(ctx, handle, req.GetString("body", ""), author, epoch)
	return result(data, t.keep(ctx, err))
}

func (t *Tools) applyNotes(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	raw, err := json.Marshal(req.GetArguments()["batch"])
	if err != nil {
		return mcpgo.NewToolResultError("batch must be a JSON array of note objects"), nil
	}
	return result(map[string]any{"ok": true}, t.keep(ctx, client.ApplyNotes(ctx, raw, epoch)))
}

func (t *Tools) listNotes(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	if client, err := t.bind(ctx); err == nil {
		notes, err := client.ListNotes(ctx, req.GetString("author", ""), req.GetString("file", ""))
		if err == nil {
			return result(notes, nil)
		}
	}
	notes, err := t.bridge.StoreNotes(req.GetString("author", ""), req.GetString("file", ""))
	return result(notes, err)
}

func (t *Tools) removeNote(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	id, err := req.RequireString("id")
	if err != nil {
		return mcpgo.NewToolResultError("id is required"), nil
	}
	return result(map[string]any{"ok": true}, t.keep(ctx, client.RemoveNote(ctx, id, epoch)))
}

func (t *Tools) clearNotes(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	data, err := client.ClearNotes(ctx, req.GetString("file", ""), req.GetBool("include_user", false), req.GetBool("confirm", false), epoch)
	return result(data, t.keep(ctx, err))
}

func (t *Tools) addMark(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	mark := session.MarkRange{
		File:  req.GetString("file", ""),
		Side:  req.GetString("side", "new"),
		Line:  int(req.GetFloat("line", 0)),
		Start: int(req.GetFloat("start", 0)),
		End:   int(req.GetFloat("end", 0)),
		Tone:  req.GetString("tone", "info"),
	}
	data, err := client.AddMark(ctx, mark, epoch)
	return result(data, t.keep(ctx, err))
}

func (t *Tools) clearMarks(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	data, err := client.ClearMarks(ctx, req.GetString("file", ""), epoch)
	return result(data, t.keep(ctx, err))
}

func (t *Tools) postChat(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	client, epoch, err := t.bindMutating(ctx)
	if err != nil {
		return result(nil, err)
	}
	text, err := req.RequireString("text")
	if err != nil {
		return mcpgo.NewToolResultError("text is required"), nil
	}
	return result(map[string]any{"ok": true}, t.keep(ctx, client.PostChat(ctx, text, req.GetString("author", t.bridge.opts.Author), epoch)))
}

func (t *Tools) pollComments(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
	fresh, err := t.bridge.PollNotes(req.GetString("cursor", ""))
	if err != nil {
		return result(nil, err)
	}
	// Notes queued by pushes but not yet handed out go through the same
	// exactly-once ledger as poll results.
	pending := t.bridge.PendingWakes()
	seen := map[string]bool{}
	for _, note := range fresh {
		seen[note.ID] = true
	}
	for _, note := range pending {
		if !seen[note.ID] {
			fresh = append(fresh, note)
		}
	}
	return result(fresh, nil)
}

// wakeContent is the channel message text: the note body plus the reply
// path, because the body is the only part a host model is guaranteed to see.
func wakeContent(note session.NoteView) string {
	return note.Body + "\n\n" + wakeInstruction(note)
}

func wakeInstruction(note session.NoteView) string {
	if strings.HasPrefix(note.ID, "session:") {
		return "Answer through the chunk MCP tools: add_note anchored on a reviewed file, or post_chat for an ephemeral footer line; a chat-only answer never reaches the reviewer."
	}
	return "Answer through the chunk MCP tools: add_note with reply_to=\"" + note.ID +
		"\" replies in this comment's thread, or post_chat for an ephemeral footer line; a chat-only answer never reaches the reviewer."
}

// --- channel wake delivery ---

// FlushWakes pushes every pending wake note to initialized clients that have
// not received it yet; failed sends stay undelivered for the next flush.
func (t *Tools) FlushWakes() {
	for _, note := range t.bridge.PendingWakes() {
		t.notifyClientSessions(note)
	}
}

func (t *Tools) notifyClientSessions(note session.NoteView) {
	params := map[string]any{"content": wakeContent(note), "meta": map[string]string{
		"note_id": note.ID, "session_id": t.bridge.statusSession(),
		"file_path": note.File, "side": note.Side,
		"start_line": strconv.Itoa(note.Start), "end_line": strconv.Itoa(note.EndLine),
		"author": note.Author, "epoch": strconv.Itoa(note.Epoch),
		"reply_to": note.ReplyTo,
	}}
	t.mu.Lock()
	ready := make([]string, 0, len(t.clients))
	for id := range t.clients {
		if !t.delivered[id][note.ID] {
			ready = append(ready, id)
		}
	}
	t.mu.Unlock()
	for _, id := range ready {
		if err := t.mcp.SendNotificationToSpecificClient(id, "notifications/claude/channel", params); err != nil {
			t.bridge.Logf("channel send failed note=%s client=%s: %v", note.ID, id, err)
			t.bridge.RequeueWake(note)
			continue
		}
		t.mu.Lock()
		if t.delivered[id] == nil {
			t.delivered[id] = map[string]bool{}
		}
		t.delivered[id][note.ID] = true
		t.mu.Unlock()
	}
}

// --- helpers ---

func (t *Tools) bind(ctx context.Context) (*session.Client, error) {
	if err := t.bridge.Bind(ctx); err != nil {
		return nil, err
	}
	t.bridge.mu.Lock()
	defer t.bridge.mu.Unlock()
	return t.bridge.client, nil
}

// bindMutating additionally refuses read-only binds up front so the agent
// sees claim_held without a round trip on every rejected write.
func (t *Tools) bindMutating(ctx context.Context) (*session.Client, int, error) {
	client, err := t.bind(ctx)
	if err != nil {
		return nil, 0, err
	}
	t.bridge.mu.Lock()
	defer t.bridge.mu.Unlock()
	if t.bridge.role != "writer" {
		return nil, 0, fmt.Errorf("claim_held: another bridge holds the writer slot")
	}
	return client, t.bridge.epochSeen, nil
}

func (t *Tools) keep(ctx context.Context, err error) error {
	t.bridge.NoteEpoch()
	if err != nil {
		if op, ok := session.AsOpError(err); ok && op.Kind == session.ErrStaleEpoch {
			t.rebindStale(ctx)
		}
	}
	return err
}

// rebindStale refreshes the cached epoch after StaleEpoch so the next call
// carries the current value; the agent still sees the rejection itself.
func (t *Tools) rebindStale(ctx context.Context) {
	t.bridge.mu.Lock()
	client := t.bridge.client
	t.bridge.mu.Unlock()
	if client == nil {
		return
	}
	if hand, err := client.Handshake(ctx); err == nil {
		t.bridge.mu.Lock()
		t.bridge.epochSeen = hand.Epoch
		t.bridge.mu.Unlock()
	}
}

func result(value any, err error) (*mcpgo.CallToolResult, error) {
	if err != nil {
		return mcpgo.NewToolResultError(err.Error()), nil
	}
	data, encodeErr := json.Marshal(value)
	if encodeErr != nil {
		return nil, fmt.Errorf("encode tool result: %w", encodeErr)
	}
	return mcpgo.NewToolResultText(string(data)), nil
}
