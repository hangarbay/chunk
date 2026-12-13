package util

import (
	"errors"
	"testing"
)

func TestNullInt(t *testing.T) {
	if got := NullInt(0); got != nil {
		t.Errorf("NullInt(0) = %v, want nil", got)
	}
	if got := NullInt(42); got != 42 {
		t.Errorf("NullInt(42) = %v, want 42", got)
	}
	if got := NullInt(-3); got != -3 {
		t.Errorf("NullInt(-3) = %v, want -3", got)
	}
}

func TestNullStr(t *testing.T) {
	if got := NullStr(""); got != nil {
		t.Errorf("NullStr(empty) = %v, want nil", got)
	}
	if got := NullStr("a"); got != "a" {
		t.Errorf("NullStr(a) = %v, want a", got)
	}
	if got := NullStr(" "); got != " " {
		t.Errorf("NullStr(space) = %v, want preserved", got)
	}
}

func TestIsBusy(t *testing.T) {
	busy := []string{
		"database is locked (5) (SQLITE_BUSY)",
		"DATABASE IS LOCKED",
		"busy timeout",
		"retry: database is locked",
	}
	for _, msg := range busy {
		if !IsBusy(errors.New(msg)) {
			t.Errorf("IsBusy(%q) = false, want true", msg)
		}
	}
	other := []string{"constraint failed: UNIQUE", "no such table", "disk I/O error", ""}
	for _, msg := range other {
		if IsBusy(errors.New(msg)) {
			t.Errorf("IsBusy(%q) = true, want false", msg)
		}
	}
	if IsBusy(nil) {
		t.Error("IsBusy(nil) = true, want false")
	}
}

func TestIsConstraint(t *testing.T) {
	if !IsConstraint(errors.New("constraint failed: CHECK constraint failed")) {
		t.Error("want true for constraint text")
	}
	if !IsConstraint(errors.New("CONSTRAINT FAILED")) {
		t.Error("want case-insensitive match")
	}
	if IsConstraint(errors.New("database is locked")) {
		t.Error("busy must not classify as constraint")
	}
	if IsConstraint(nil) {
		t.Error("IsConstraint(nil) = true, want false")
	}
}

func TestIsReadOnly(t *testing.T) {
	if !IsReadOnly(errors.New("attempt to write a readonly database (8)")) {
		t.Error("want true for readonly text")
	}
	if !IsReadOnly(errors.New("operation not permitted on read-only file system")) {
		t.Error("want true for hyphenated text")
	}
	if IsReadOnly(errors.New("database is locked")) {
		t.Error("busy must not classify as read-only")
	}
	if IsReadOnly(nil) {
		t.Error("IsReadOnly(nil) = true, want false")
	}
}

func TestPredicatesDoNotOverlap(t *testing.T) {
	msgs := []string{
		"database is locked",
		"constraint failed",
		"readonly database",
	}
	for _, msg := range msgs {
		err := errors.New(msg)
		hits := 0
		for _, p := range []func(error) bool{IsBusy, IsConstraint, IsReadOnly} {
			if p(err) {
				hits++
			}
		}
		if hits != 1 {
			t.Errorf("%q matched %d predicates, want exactly 1", msg, hits)
		}
	}
}
