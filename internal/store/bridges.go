package store

import (
	"database/sql"
	"errors"
	"time"
)

// ErrNoBindRequest reports that a bridge has no pending connect request.
var ErrNoBindRequest = errors.New("no bind request")

// BridgeRow is one running `chunk mcp` process advertising itself for
// manual connect. Rows are heartbeats: a row is live only while its
// seen_at keeps refreshing, so a killed bridge needs no cleanup.
type BridgeRow struct {
	ID     string
	PID    int
	CWD    string
	Author string
	// Harness names the agent host (crush, claude-code, ...) shown in the
	// TUI footer and picker.
	Harness string
	// BoundTo is the session id this bridge attached to; empty means the
	// bridge is started but waiting — the unconnected lifecycle state.
	BoundTo   string
	StartedAt string
	SeenAt    string
}

// BindRequest asks one bridge to attach to one session regardless of
// directory matching; the bridge consumes and deletes it.
type BindRequest struct {
	BridgeID  string
	SessionID string
	CreatedAt string
}

func scanBridge(r *sql.Rows) (BridgeRow, error) {
	var row BridgeRow
	err := r.Scan(&row.ID, &row.PID, &row.CWD, &row.Author, &row.Harness, &row.BoundTo, &row.StartedAt, &row.SeenAt)
	return row, err
}

// UpsertBridge records one presence heartbeat.
func (s *Store) UpsertBridge(row BridgeRow) error {
	if row.ID == "" {
		return s.write(`INSERT INTO bridges (id, pid, cwd, author, started_at, seen_at)
			VALUES ('', 0, '', '', '', '')`)
	}
	return s.write(`INSERT INTO bridges (id, pid, cwd, author, harness, bound_to, started_at, seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET pid = excluded.pid, cwd = excluded.cwd,
		author = excluded.author, harness = excluded.harness,
		bound_to = excluded.bound_to, seen_at = excluded.seen_at`,
		row.ID, row.PID, row.CWD, row.Author, row.Harness, row.BoundTo, row.StartedAt, row.SeenAt)
}

// FetchLiveBridges lists rows whose heartbeat is newer than maxAge.
func (s *Store) FetchLiveBridges(maxAge time.Duration) ([]BridgeRow, error) {
	cutoff := time.Now().UTC().Add(-maxAge).Format(time.RFC3339Nano)
	return all(s.db, scanBridge, `SELECT id, pid, cwd, author, harness, bound_to, started_at, seen_at
		FROM bridges WHERE seen_at > ? ORDER BY started_at`, cutoff)
}

// DeleteBridge drops one presence row.
func (s *Store) DeleteBridge(id string) error {
	return s.write(`DELETE FROM bridges WHERE id = ?`, id)
}

// PutBindRequest queues an attach request for one bridge, replacing any
// earlier request for the same bridge.
func (s *Store) PutBindRequest(req BindRequest) error {
	if req.BridgeID == "" || req.SessionID == "" {
		return s.write(`INSERT INTO bind_requests (bridge_id, session_id, created_at)
			VALUES ('', '', '')`)
	}
	return s.write(`INSERT INTO bind_requests (bridge_id, session_id, created_at)
		VALUES (?, ?, ?)
		ON CONFLICT(bridge_id) DO UPDATE SET session_id = excluded.session_id,
		created_at = excluded.created_at`, req.BridgeID, req.SessionID, req.CreatedAt)
}

// FetchBindRequest returns the pending request for one bridge, if any.
func (s *Store) FetchBindRequest(bridgeID string) (BindRequest, error) {
	var req BindRequest
	err := s.db.QueryRow(`SELECT bridge_id, session_id, created_at
		FROM bind_requests WHERE bridge_id = ?`, bridgeID).
		Scan(&req.BridgeID, &req.SessionID, &req.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BindRequest{}, ErrNoBindRequest
	}
	if err != nil {
		return BindRequest{}, classify(err)
	}
	return req, nil
}

// DeleteBindRequest removes the pending request once consumed.
func (s *Store) DeleteBindRequest(bridgeID string) error {
	return s.write(`DELETE FROM bind_requests WHERE bridge_id = ?`, bridgeID)
}

// ClearBridgeBindings blanks bound_to for every bridge that named one
// session, so a closed review leaves no bridge listed as connected.
func (s *Store) ClearBridgeBindings(sessionID string) error {
	if sessionID == "" {
		return nil
	}
	return s.write(`UPDATE bridges SET bound_to = '' WHERE bound_to = ?`, sessionID)
}

// ClearBridgeBinding blanks one bridge's bound_to when the session revokes it
// ahead of that bridge's next heartbeat.
func (s *Store) ClearBridgeBinding(bridgeID string) error {
	if bridgeID == "" {
		return nil
	}
	return s.write(`UPDATE bridges SET bound_to = '' WHERE id = ?`, bridgeID)
}

// DeleteBindRequestsForSession removes pending connect requests aimed at one
// session, used when the session itself goes away.
func (s *Store) DeleteBindRequestsForSession(sessionID string) error {
	if sessionID == "" {
		return nil
	}
	return s.write(`DELETE FROM bind_requests WHERE session_id = ?`, sessionID)
}

// DeleteLegacyUnbindRequests clears rows from the retired unbind_requests
// table for one session; disconnects no longer persist a request.
func (s *Store) DeleteLegacyUnbindRequests(sessionID string) error {
	if sessionID == "" {
		return nil
	}
	return s.write(`DELETE FROM unbind_requests WHERE session_id = ?`, sessionID)
}
