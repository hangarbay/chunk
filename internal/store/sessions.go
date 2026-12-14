package store

import (
	"github.com/hangarbay/chunk/internal/util"

	"database/sql"
	"fmt"
	"strings"
)

const sessionCols = `id, repo_root, session_path, pid, socket, build, state, epoch, writer_pid, started_at`

// SessionRow is one live (or not-yet-pruned) TUI session. WriterPID is
// zero when no agent bridge holds the session; it is a display-only
// mirror of the TUI's in-memory writer slot.
type SessionRow struct {
	ID          string
	RepoRoot    string
	SessionPath string
	PID         int
	Socket      string
	Build       string
	State       State
	Epoch       int
	WriterPID   int
	StartedAt   string
}

func scanSession(r *sql.Rows) (SessionRow, error) {
	var (
		row    SessionRow
		state  string
		writer sql.NullInt64
	)
	err := r.Scan(&row.ID, &row.RepoRoot, &row.SessionPath, &row.PID, &row.Socket,
		&row.Build, &state, &row.Epoch, &writer, &row.StartedAt)
	if err != nil {
		return row, err
	}
	row.State = State(state)
	if writer.Valid {
		row.WriterPID = int(writer.Int64)
	}
	return row, nil
}

func (r SessionRow) validate() error {
	var missing []string
	if r.ID == "" {
		missing = append(missing, "id")
	}
	if r.RepoRoot == "" {
		missing = append(missing, "repo_root")
	}
	if r.SessionPath == "" {
		missing = append(missing, "session_path")
	}
	if r.Socket == "" {
		missing = append(missing, "socket")
	}
	if r.Build == "" {
		missing = append(missing, "build")
	}
	if r.StartedAt == "" {
		missing = append(missing, "started_at")
	}
	switch r.State {
	case StateOpening, StateActive, StateReload, StateEnding:
	default:
		missing = append(missing, fmt.Sprintf("state %q", r.State))
	}
	if r.Epoch < 0 {
		missing = append(missing, "epoch < 0")
	}
	if r.PID <= 0 {
		missing = append(missing, "pid")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: session %v", ErrConstraintViolation, strings.Join(missing, ", "))
	}
	return nil
}

// UpsertSession commits the row, replacing any previous row with the
// same id.
func (s *Store) UpsertSession(r SessionRow) error {
	if err := r.validate(); err != nil {
		return err
	}
	return s.write(`
INSERT INTO sessions (`+sessionCols+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	repo_root = excluded.repo_root,
	session_path = excluded.session_path,
	pid = excluded.pid,
	socket = excluded.socket,
	build = excluded.build,
	state = excluded.state,
	epoch = excluded.epoch,
	writer_pid = excluded.writer_pid,
	started_at = excluded.started_at`,
		r.ID, r.RepoRoot, r.SessionPath, r.PID, r.Socket, r.Build,
		string(r.State), r.Epoch, util.NullInt(r.WriterPID), r.StartedAt)
}

// FetchSessions lists rows, optionally filtered by repository root and
// session path for caller-side cwd matching. Empty filters match all.
func (s *Store) FetchSessions(repoRoot, sessionPath string) ([]SessionRow, error) {
	query := `SELECT ` + sessionCols + ` FROM sessions`
	var where []string
	var args []any
	if repoRoot != "" {
		where = append(where, "repo_root = ?")
		args = append(args, repoRoot)
	}
	if sessionPath != "" {
		where = append(where, "session_path = ?")
		args = append(args, sessionPath)
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	return all(s.db, scanSession, query, args...)
}

// DeleteSession removes the session row at clean exit; note rows keep
// existing and their session_id reverts to NULL.
func (s *Store) DeleteSession(id string) error {
	if id == "" {
		return fmt.Errorf("%w: empty session id", ErrConstraintViolation)
	}
	return s.write(`DELETE FROM sessions WHERE id = ?`, id)
}

// SetSessionWriter mirrors the writer-slot holder onto the row; pid zero
// clears the mirror. The value is display-only and dies with the row.
func (s *Store) SetSessionWriter(id string, pid int) error {
	if id == "" {
		return fmt.Errorf("%w: empty session id", ErrConstraintViolation)
	}
	return s.write(`UPDATE sessions SET writer_pid = ? WHERE id = ?`, util.NullInt(pid), id)
}

// SetSessionState moves the row through the lifecycle and tracks the epoch.
func (s *Store) SetSessionState(id, state string, epoch int) error {
	if id == "" {
		return fmt.Errorf("%w: empty session id", ErrConstraintViolation)
	}
	return s.write(`UPDATE sessions SET state = ?, epoch = ? WHERE id = ?`, state, epoch, id)
}

// PruneStale deletes each named session row atomically.
func (s *Store) PruneStale(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("%w: empty session id", ErrConstraintViolation)
		}
	}
	return s.writeTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := exec(tx, `DELETE FROM sessions WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}
