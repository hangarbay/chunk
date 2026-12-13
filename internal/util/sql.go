// Package util holds small shared helpers used across chunk packages.
package util

import "strings"

// NullInt maps zero to a SQL NULL for optional integer columns.
func NullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

// NullStr maps the empty string to a SQL NULL for optional text columns.
func NullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// IsBusy reports the SQLite driver's "write lock held past busy_timeout"
// error text.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "busy")
}

// IsConstraint reports SQLite CHECK/UNIQUE/NOT NULL violations.
func IsConstraint(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint failed")
}

// IsReadOnly reports attempts to write a read-only SQLite database.
func IsReadOnly(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "readonly database") || strings.Contains(msg, "read-only")
}
