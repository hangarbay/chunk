// Package store persists chunk's cross-process state in one SQLite
// database per user at ~/.chunk/chunk.db, as specified by the
// runtime.store ascii module: session rows, durable note rows keyed by
// repository root and diff identity, and user-saved preference rows.
//
// Concurrency follows the spec: any number of chunk processes may read
// while write transactions are short, serialized, and bounded by a busy
// timeout that surfaces as ErrBusyTimeout instead of a hang. An older
// build that opens a newer database keeps read access and refuses all
// writes with ErrVersionMismatch.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// SchemaVersion is the store layout this build understands.
const SchemaVersion = 4

// DefaultBusyTimeout bounds how long a write transaction waits for the
// lock before returning ErrBusyTimeout.
const DefaultBusyTimeout = 2 * time.Second

var (
	// ErrBusyTimeout is StoreError.BusyTimeout: retryable.
	ErrBusyTimeout = errors.New("store: busy past timeout")
	// ErrVersionMismatch is StoreError.VersionMismatch: terminal for
	// writes; an older build must upgrade before mutating.
	ErrVersionMismatch = errors.New("store: schema version mismatch")
	// ErrConstraintViolation is StoreError.ConstraintViolation.
	ErrConstraintViolation = errors.New("store: constraint violated")
	// ErrUnwritable is StoreError.Unwritable.
	ErrUnwritable = errors.New("store: unwritable")
)

// Scope selects the preference namespace a row belongs to.
type Scope string

const (
	ScopeGlobal     Scope = "global"
	ScopeRepository Scope = "repository"
)

// Classification is the note vocabulary: Local versus RemoteReview.
type Classification string

const (
	ClassLocal        Classification = "Local"
	ClassRemoteReview Classification = "RemoteReview"
)

// Side selects the diff side a note range is anchored to.
type Side string

const (
	SideOld Side = "Old"
	SideNew Side = "New"
)

// State is the session lifecycle state stored on the row; Ended rows
// are deleted and never persisted.
type State string

const (
	StateOpening State = "Opening"
	StateActive  State = "Active"
	StateReload  State = "Reload"
	StateEnding  State = "Ending"
)

// Options tunes Open behavior.
type Options struct {
	BusyTimeout time.Duration
}

// Store is an open handle to the chunk database.
type Store struct {
	db       *sql.DB
	path     string
	writable bool
}

// DefaultDir returns ~/.chunk, creating nothing.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnwritable, err)
	}
	return filepath.Join(home, ".chunk"), nil
}

// DefaultPath returns ~/.chunk/chunk.db.
func DefaultPath() (string, error) {
	dir, err := DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "chunk.db"), nil
}

// RunDir returns ~/.chunk/run, the directory for per-session unix sockets.
// Socket names live under here to stay within unix socket path length limits.
func RunDir() (string, error) {
	dir, err := DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "run"), nil
}

const schema = `
CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE sessions (
	id           TEXT PRIMARY KEY,
	repo_root    TEXT NOT NULL,
	session_path TEXT NOT NULL,
	pid          INTEGER NOT NULL,
	socket       TEXT NOT NULL,
	build        TEXT NOT NULL,
	state        TEXT NOT NULL CHECK (state IN ('Opening','Active','Reload','Ending')),
	epoch        INTEGER NOT NULL CHECK (epoch >= 0),
	writer_pid   INTEGER,
	started_at   TEXT NOT NULL
);
CREATE INDEX idx_sessions_scope ON sessions (repo_root, session_path);
CREATE TABLE notes (
	id             TEXT PRIMARY KEY,
	repo_root      TEXT NOT NULL,
	diff_key       TEXT NOT NULL,
	session_id     TEXT REFERENCES sessions(id) ON DELETE SET NULL,
	author         TEXT NOT NULL,
	classification TEXT NOT NULL CHECK (classification IN ('Local','RemoteReview')),
	file_path      TEXT NOT NULL,
	side           TEXT NOT NULL CHECK (side IN ('Old','New')),
	start_line     INTEGER NOT NULL CHECK (start_line >= 1),
	end_line       INTEGER NOT NULL,
	body           TEXT NOT NULL,
	reply_to       TEXT,
	created_at     TEXT NOT NULL,
	CHECK (end_line >= start_line)
);
CREATE INDEX idx_notes_key ON notes (repo_root, diff_key);
CREATE TABLE preferences (
	scope      TEXT NOT NULL CHECK (scope IN ('global','repository')),
	repo_root  TEXT NOT NULL DEFAULT '',
	key        TEXT NOT NULL,
	value      TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (scope, repo_root, key)
);
CREATE TABLE bridges (
	id         TEXT PRIMARY KEY,
	pid        INTEGER NOT NULL,
	cwd        TEXT NOT NULL,
	author     TEXT NOT NULL,
	harness    TEXT NOT NULL DEFAULT '',
	bound_to   TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	seen_at    TEXT NOT NULL
);
CREATE TABLE bind_requests (
	bridge_id  TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE unbind_requests (
	bridge_id  TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	created_at TEXT NOT NULL
);
`

// Open prepares the database at path, creating it with owner-only
// permissions when absent. An empty path uses DefaultPath.
func Open(path string, opts Options) (*Store, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return nil, err
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return nil, fmt.Errorf("%w: %v", ErrUnwritable, err)
		}
	}
	// Best effort ownership tightening: an existing directory we cannot
	// chmod may still be perfectly usable (read-only mounts, sandboxes).
	_ = os.Chmod(dir, 0o700)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnwritable, err)
		}
		f.Close()
	}
	_ = os.Chmod(path, 0o600)
	timeout := opts.BusyTimeout
	if timeout <= 0 {
		timeout = DefaultBusyTimeout
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)",
		url.PathEscape(path), timeout.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, classify(err)
	}
	db.SetMaxOpenConns(8)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, classify(err)
	}
	s := &Store{db: db, path: path}
	fresh, err := s.isFresh()
	if err != nil {
		db.Close()
		return nil, err
	}
	if fresh {
		if err := s.create(); err != nil {
			db.Close()
			return nil, err
		}
		s.writable = true
		return s, nil
	}
	onDisk, err := s.version()
	if err != nil {
		db.Close()
		return nil, err
	}
	switch {
	case onDisk > SchemaVersion:
		s.writable = false
	case onDisk < SchemaVersion:
		if err := s.migrate(onDisk); err != nil {
			db.Close()
			return nil, err
		}
		s.writable = true
	default:
		s.writable = true
	}
	return s, nil
}

// migrate upgrades an older database layout in place. v1 lacked the bridge
// presence and bind-request tables; both are pure additions, so notes and
// sessions survive untouched.
func (s *Store) migrate(from int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return classify(err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS bridges (
		id         TEXT PRIMARY KEY,
		pid        INTEGER NOT NULL,
		cwd        TEXT NOT NULL,
		author     TEXT NOT NULL,
		bound_to   TEXT NOT NULL DEFAULT '',
		started_at TEXT NOT NULL,
		seen_at    TEXT NOT NULL
	)`); err != nil {
		_ = tx.Rollback()
		return classify(err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS bind_requests (
		bridge_id  TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		created_at TEXT NOT NULL
	)`); err != nil {
		_ = tx.Rollback()
		return classify(err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS unbind_requests (
		bridge_id  TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		created_at TEXT NOT NULL
	)`); err != nil {
		_ = tx.Rollback()
		return classify(err)
	}
	// v2 databases have the tables but no bind-state column.
	if !hasColumn(tx, "bridges", "bound_to") {
		if _, err := tx.Exec(`ALTER TABLE bridges ADD COLUMN bound_to TEXT NOT NULL DEFAULT ''`); err != nil {
			_ = tx.Rollback()
			return classify(err)
		}
	}
	// v3 databases lack the harness column.
	if !hasColumn(tx, "bridges", "harness") {
		if _, err := tx.Exec(`ALTER TABLE bridges ADD COLUMN harness TEXT NOT NULL DEFAULT ''`); err != nil {
			_ = tx.Rollback()
			return classify(err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('schema_version', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, fmt.Sprint(SchemaVersion)); err != nil {
		_ = tx.Rollback()
		return classify(err)
	}
	if err := tx.Commit(); err != nil {
		return classify(err)
	}
	return nil
}

func hasColumn(tx *sql.Tx, table, column string) bool {
	var count int
	row := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column)
	if err := row.Scan(&count); err != nil {
		return false
	}
	return count > 0
}

// Path reports the database file backing this handle.
func (s *Store) Path() string { return s.path }

// Writable reports whether this build may mutate the database.
func (s *Store) Writable() bool { return s.writable }

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) isFresh() (bool, error) {
	var name string
	err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='meta'`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, classify(err)
	}
	return false, nil
}

func (s *Store) create() error {
	tx, err := s.db.Begin()
	if err != nil {
		return classify(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return classify(err)
	}
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, fmt.Sprint(SchemaVersion)); err != nil {
		return classify(err)
	}
	return classify(tx.Commit())
}

func (s *Store) version() (int, error) {
	var raw string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&raw); err != nil {
		return 0, classify(err)
	}
	var v int
	if _, err := fmt.Sscan(raw, &v); err != nil {
		return 0, classify(err)
	}
	return v, nil
}

func (s *Store) checkWritable() error {
	if !s.writable {
		return fmt.Errorf("%w: database holds a newer schema than this build", ErrVersionMismatch)
	}
	return nil
}

func (s *Store) write(query string, args ...any) error {
	if err := s.checkWritable(); err != nil {
		return err
	}
	return exec(s.db, query, args...)
}

func (s *Store) writeTx(fn func(tx *sql.Tx) error) error {
	if err := s.checkWritable(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return classify(err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return classify(tx.Commit())
}
