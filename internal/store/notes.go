package store

import (
	"github.com/hangarbay/chunk/internal/util"

	"database/sql"
	"fmt"
	"strings"
)

const noteCols = `id, repo_root, diff_key, session_id, author, classification,
	file_path, side, start_line, end_line, body, reply_to, created_at`

// NoteRow is one durable review comment. SessionID and ReplyTo are
// empty for absent. Lines are 1-based; ranges include both ends.
type NoteRow struct {
	ID             string
	RepoRoot       string
	DiffKey        string
	SessionID      string
	Author         string
	Classification Classification
	FilePath       string
	Side           Side
	StartLine      int
	EndLine        int
	Body           string
	ReplyTo        string
	CreatedAt      string
}

func scanNote(r *sql.Rows) (NoteRow, error) {
	var (
		row     NoteRow
		class   string
		side    string
		session sql.NullString
		reply   sql.NullString
	)
	err := r.Scan(&row.ID, &row.RepoRoot, &row.DiffKey, &session, &row.Author,
		&class, &row.FilePath, &side, &row.StartLine, &row.EndLine,
		&row.Body, &reply, &row.CreatedAt)
	if err != nil {
		return row, err
	}
	row.Classification = Classification(class)
	row.Side = Side(side)
	row.SessionID = session.String
	row.ReplyTo = reply.String
	return row, nil
}

func (r NoteRow) validate() error {
	var missing []string
	if r.ID == "" {
		missing = append(missing, "id")
	}
	if r.RepoRoot == "" {
		missing = append(missing, "repo_root")
	}
	if r.DiffKey == "" {
		missing = append(missing, "diff_key")
	}
	if r.Author == "" {
		missing = append(missing, "author")
	}
	if r.FilePath == "" {
		missing = append(missing, "file_path")
	}
	if r.CreatedAt == "" {
		missing = append(missing, "created_at")
	}
	switch r.Classification {
	case ClassLocal, ClassRemoteReview:
	default:
		missing = append(missing, fmt.Sprintf("classification %q", r.Classification))
	}
	switch r.Side {
	case SideOld, SideNew:
	default:
		missing = append(missing, fmt.Sprintf("side %q", r.Side))
	}
	if r.StartLine < 1 {
		missing = append(missing, "start_line < 1")
	}
	if r.EndLine < r.StartLine {
		missing = append(missing, fmt.Sprintf("end_line %d below start_line %d", r.EndLine, r.StartLine))
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: note %s: %s", ErrConstraintViolation, r.ID, strings.Join(missing, ", "))
	}
	return nil
}

// WriteNoteBatch applies every row in one transaction; any invalid row
// aborts the whole batch with nothing committed.
func (s *Store) WriteNoteBatch(rows []NoteRow) error {
	for _, r := range rows {
		if err := r.validate(); err != nil {
			return err
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return s.writeTx(func(tx *sql.Tx) error {
		for _, r := range rows {
			if err := exec(tx, noteUpsert, r.ID, r.RepoRoot, r.DiffKey,
				util.NullStr(r.SessionID), r.Author, string(r.Classification),
				r.FilePath, string(r.Side), r.StartLine, r.EndLine,
				r.Body, util.NullStr(r.ReplyTo), r.CreatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

const noteUpsert = `
INSERT INTO notes (` + noteCols + `)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	repo_root = excluded.repo_root,
	diff_key = excluded.diff_key,
	session_id = excluded.session_id,
	author = excluded.author,
	classification = excluded.classification,
	file_path = excluded.file_path,
	side = excluded.side,
	start_line = excluded.start_line,
	end_line = excluded.end_line,
	body = excluded.body,
	reply_to = excluded.reply_to`

// FetchNotes returns notes for one repository and diff identity, oldest
// first; author and file narrow further when non-nil.
func (s *Store) FetchNotes(repoRoot, diffKey string, author, file *string) ([]NoteRow, error) {
	if repoRoot == "" || diffKey == "" {
		return nil, fmt.Errorf("%w: repo_root and diff_key required", ErrConstraintViolation)
	}
	query := `SELECT ` + noteCols + ` FROM notes WHERE repo_root = ? AND diff_key = ?`
	args := []any{repoRoot, diffKey}
	if author != nil {
		query += " AND author = ?"
		args = append(args, *author)
	}
	if file != nil {
		query += " AND file_path = ?"
		args = append(args, *file)
	}
	query += " ORDER BY created_at, id"
	return all(s.db, scanNote, query, args...)
}

// FetchNotesByRepo returns every note for one repository across all its
// diffs, oldest first, for callers that lack the diff identity of a closed
// session (the bridge poll path).
func (s *Store) FetchNotesByRepo(repoRoot string, since string) ([]NoteRow, error) {
	if repoRoot == "" {
		return nil, fmt.Errorf("%w: repo_root required", ErrConstraintViolation)
	}
	query := `SELECT ` + noteCols + ` FROM notes WHERE repo_root = ?`
	args := []any{repoRoot}
	if since != "" {
		query += " AND created_at > ?"
		args = append(args, since)
	}
	query += " ORDER BY created_at, id"
	return all(s.db, scanNote, query, args...)
}

// DeleteNotes removes the named rows in one transaction. Reply-thread
// cleanup is decided by callers that own thread semantics.
func (s *Store) DeleteNotes(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("%w: empty note id", ErrConstraintViolation)
		}
	}
	return s.writeTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := exec(tx, `DELETE FROM notes WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearNotes removes notes for one diff. Empty file matches every file;
// an empty classification list clears every category.
func (s *Store) ClearNotes(repoRoot, diffKey, file string, classifications []Classification) error {
	if repoRoot == "" || diffKey == "" {
		return fmt.Errorf("%w: repo_root and diff_key required", ErrConstraintViolation)
	}
	query := `DELETE FROM notes WHERE repo_root = ? AND diff_key = ?`
	args := []any{repoRoot, diffKey}
	if file != "" {
		query += " AND file_path = ?"
		args = append(args, file)
	}
	if len(classifications) > 0 {
		query += " AND classification IN (" + strings.TrimSuffix(strings.Repeat("?,", len(classifications)), ",") + ")"
		for _, c := range classifications {
			args = append(args, string(c))
		}
	}
	return s.write(query, args...)
}
