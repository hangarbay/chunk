package store

import (
	"github.com/hangarbay/chunk/internal/util"
	"database/sql"
	"fmt"
)

// executor lets the same call run on the pooled handle or an open
// transaction.
type executor interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
}

func exec(db executor, query string, args ...any) error {
	_, err := db.Exec(query, args...)
	return classify(err)
}

func all[T any](db executor, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, classify(err)
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, classify(err)
		}
		out = append(out, value)
	}
	return out, classify(rows.Err())
}

func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case util.IsBusy(err):
		return fmt.Errorf("%w: %v", ErrBusyTimeout, err)
	case util.IsConstraint(err):
		return fmt.Errorf("%w: %v", ErrConstraintViolation, err)
	case util.IsReadOnly(err):
		return fmt.Errorf("%w: %v", ErrUnwritable, err)
	default:
		return err
	}
}
