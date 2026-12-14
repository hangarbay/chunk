// Package session implements the runtime/sessions control plane: one HTTP
// API per live TUI session served over its private unix socket, the client
// the MCP bridge speaks, and store-backed session discovery by repository.
// There is no daemon: the database rows plus the sockets are the whole
// protocol surface.
package session

import (
	"errors"
	"fmt"
)

// Build identifies the running chunk build for the connection handshake.
// Populated from main; a mismatch rejects mutating requests only.
var Build = "dev"

// Errors named by the runtime.sessions spec.
const (
	ErrUnknownSession = "unknown_session"
	ErrAmbiguous      = "ambiguous_session"
	ErrStaleEpoch     = "stale_epoch"
	ErrBuildMismatch  = "build_mismatch"
	ErrClaimHeld      = "claim_held"
	ErrSessionHeld    = "session_held"
	ErrInvalidAnchor  = "invalid_anchor"
	ErrNotFound       = "not_found"
	ErrNotReloadable  = "not_reloadable"
	ErrBusy           = "busy_timeout"
	ErrUnwritable     = "unwritable"
)

// OpError is a named operation error carried across the wire.
type OpError struct {
	Kind   string
	Detail string
}

func (e *OpError) Error() string {
	if e.Detail != "" {
		return e.Kind + ": " + e.Detail
	}
	return e.Kind
}

func newOpError(kind, format string, args ...any) *OpError {
	return &OpError{Kind: kind, Detail: fmt.Sprintf(format, args...)}
}

// NewOpError builds a named operation error for controllers.
func NewOpError(kind, format string, args ...any) *OpError {
	return newOpError(kind, format, args...)
}

// AsOpError extracts an OpError from any error chain.
func AsOpError(err error) (*OpError, bool) {
	var opErr *OpError
	if errors.As(err, &opErr) {
		return opErr, true
	}
	return nil, false
}

// NoteHandle anchors one note in the active changeset. Side is "old" or
// "new"; lines are 1-based and counted in runes' line numbers.
type NoteHandle struct {
	File    string `json:"file"`
	Side    string `json:"side"`
	Start   int    `json:"start_line"`
	End     int    `json:"end_line"`
	ReplyTo string `json:"reply_to,omitempty"`
}

// MarkRange is a visual-only rune-offset span on one rendered line.
type MarkRange struct {
	File  string `json:"file"`
	Side  string `json:"side"`
	Line  int    `json:"line"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Tone  string `json:"tone"`
}

// NavigateTarget addresses a position in the review; exactly one locator
// is required alongside File for absolute targets.
type NavigateTarget struct {
	File     string `json:"file,omitempty"`
	Hunk     int    `json:"hunk,omitempty"`
	OldLine  int    `json:"old_line,omitempty"`
	NewLine  int    `json:"new_line,omitempty"`
	Note     string `json:"note,omitempty"`
	Relative string `json:"relative,omitempty"`
}

// ReloadCommand names a replacement review source.
type ReloadCommand struct {
	Verb     string `json:"verb"`
	Ref      string `json:"ref,omitempty"`
	Pathspec string `json:"pathspec,omitempty"`
	Source   string `json:"source,omitempty"`
}

// NoteView is one note rendered for control responses.
type NoteView struct {
	ID             string   `json:"id"`
	File           string   `json:"file_path"`
	Side           string   `json:"side"`
	Start          int      `json:"start_line"`
	EndLine        int      `json:"end_line"`
	Body           string   `json:"body"`
	Author         string   `json:"author"`
	Files          []string `json:"files,omitempty"`
	ReplyTo        string   `json:"reply_to,omitempty"`
	Classification string   `json:"classification"`
	CreatedAt      string   `json:"created_at"`
	Epoch          int      `json:"epoch,omitempty"`
}

// Event is one pushed review event on the subscription stream.
type Event struct {
	Kind   string            `json:"kind"`
	Epoch  int               `json:"epoch"`
	NoteID string            `json:"note_id,omitempty"`
	File   string            `json:"file,omitempty"`
	Data   map[string]string `json:"data,omitempty"`
}

// Event kinds from runtime.sessions.
const (
	EventFocusChanged    = "focus_changed"
	EventNoteChanged     = "note_changed"
	EventMarkChanged     = "mark_changed"
	EventContentReloaded = "content_reloaded"
	EventSessionOpened   = "session_opened"
	EventSessionClosed   = "session_closed"
	EventWriterReleased  = "writer_released"
)

// Envelope wraps every JSON response body.
type Envelope struct {
	OK        bool   `json:"ok"`
	Data      any    `json:"data,omitempty"`
	Error     string `json:"error,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Epoch     int    `json:"epoch"`
	HolderPID int    `json:"holder_pid,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// HandshakeData answers GET /v1/handshake.
type HandshakeData struct {
	Build     string `json:"build"`
	SessionID string `json:"session_id"`
	State     string `json:"state"`
	Epoch     int    `json:"epoch"`
	Role      string `json:"role,omitempty"`
	HolderPID int    `json:"holder_pid,omitempty"`
}
