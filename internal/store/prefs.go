package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// PreferenceRow is one explicitly saved setting. RepoRoot is empty for
// ScopeGlobal and required for ScopeRepository.
type PreferenceRow struct {
	Scope     Scope
	RepoRoot  string
	Key       string
	Value     string
	UpdatedAt string
}

func scanPreference(r *sql.Rows) (PreferenceRow, error) {
	var (
		row   PreferenceRow
		scope string
	)
	if err := r.Scan(&scope, &row.RepoRoot, &row.Key, &row.Value, &row.UpdatedAt); err != nil {
		return row, err
	}
	row.Scope = Scope(scope)
	return row, nil
}

func (r PreferenceRow) validate() error {
	var missing []string
	if r.Key == "" {
		missing = append(missing, "key")
	}
	if r.UpdatedAt == "" {
		missing = append(missing, "updated_at")
	}
	switch r.Scope {
	case ScopeGlobal:
		if r.RepoRoot != "" {
			missing = append(missing, "repo_root set for global scope")
		}
	case ScopeRepository:
		if r.RepoRoot == "" {
			missing = append(missing, "repo_root required for repository scope")
		}
	default:
		missing = append(missing, fmt.Sprintf("scope %q", r.Scope))
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: preference %s: %s", ErrConstraintViolation, r.Key, strings.Join(missing, ", "))
	}
	return nil
}

// SavePreferences upserts every row in one transaction, changing
// nothing when any row is invalid.
func (s *Store) SavePreferences(rows []PreferenceRow) error {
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
			if err := exec(tx, preferenceUpsert, string(r.Scope), r.RepoRoot,
				r.Key, r.Value, r.UpdatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

const preferenceUpsert = `
INSERT INTO preferences (scope, repo_root, key, value, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(scope, repo_root, key) DO UPDATE SET
	value = excluded.value,
	updated_at = excluded.updated_at`

// FetchPreferences lists stored settings for one scope; repoRoot narrows
// repository scope and is ignored for global scope.
func (s *Store) FetchPreferences(scope Scope, repoRoot string) ([]PreferenceRow, error) {
	if scope != ScopeGlobal && scope != ScopeRepository {
		return nil, fmt.Errorf("%w: scope %q", ErrConstraintViolation, scope)
	}
	query := `SELECT scope, repo_root, key, value, updated_at FROM preferences WHERE scope = ?`
	args := []any{string(scope)}
	if scope == ScopeRepository && repoRoot != "" {
		query += " AND repo_root = ?"
		args = append(args, repoRoot)
	}
	query += " ORDER BY repo_root, key"
	return all(s.db, scanPreference, query, args...)
}
