package store

import (
	"errors"
	"testing"
)

func TestSessionUpsertRoundTrip(t *testing.T) {
	s := openTest(t)
	r := sessionRow("A")
	r.WriterPID = 777
	if err := s.UpsertSession(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.FetchSessions("/repo/x", "/repo/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1", len(got))
	}
	back := got[0]
	if back.ID != "A" || back.RepoRoot != "/repo/x" || back.SessionPath != "/repo/x" {
		t.Fatalf("keys lost: %+v", back)
	}
	if back.PID != 4242 || back.Socket == "" || back.Build != "build-1" {
		t.Fatalf("fields lost: %+v", back)
	}
	if back.State != StateActive || back.Epoch != 1 || back.WriterPID != 777 {
		t.Fatalf("state mirror lost: %+v", back)
	}
	if back.StartedAt == "" {
		t.Fatal("started_at lost")
	}
}

func TestSessionUpsertReplacesSameID(t *testing.T) {
	s := openTest(t)
	if err := s.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	r := sessionRow("A")
	r.Epoch = 2
	r.State = StateReload
	if err := s.UpsertSession(r); err != nil {
		t.Fatal(err)
	}
	again, err := s.FetchSessions("", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 {
		t.Fatalf("upsert duplicated rows: %+v", again)
	}
	if again[0].Epoch != 2 || again[0].State != StateReload {
		t.Fatalf("upsert did not replace: %+v", again[0])
	}
}

func TestSessionWriterPIDNullRoundTrip(t *testing.T) {
	s := openTest(t)
	bound := sessionRow("A")
	bound.WriterPID = 99
	if err := s.UpsertSession(bound); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.FetchSessions("", "")
	if rows[0].WriterPID != 99 {
		t.Fatalf("writer mirror = %d, want 99", rows[0].WriterPID)
	}
	if err := s.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.FetchSessions("", "")
	if rows[0].WriterPID != 0 {
		t.Fatalf("cleared writer = %d, want 0", rows[0].WriterPID)
	}
}

func TestSessionValidation(t *testing.T) {
	s := openTest(t)
	cases := []struct {
		name string
		mut  func(r *SessionRow)
	}{
		{"empty id", func(r *SessionRow) { r.ID = "" }},
		{"empty repo", func(r *SessionRow) { r.RepoRoot = "" }},
		{"empty path", func(r *SessionRow) { r.SessionPath = "" }},
		{"empty socket", func(r *SessionRow) { r.Socket = "" }},
		{"empty build", func(r *SessionRow) { r.Build = "" }},
		{"empty started", func(r *SessionRow) { r.StartedAt = "" }},
		{"bad state", func(r *SessionRow) { r.State = "Zombie" }},
		{"negative epoch", func(r *SessionRow) { r.Epoch = -1 }},
		{"bad pid", func(r *SessionRow) { r.PID = 0 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := sessionRow("A")
			c.mut(&r)
			if err := s.UpsertSession(r); !errors.Is(err, ErrConstraintViolation) {
				t.Errorf("err = %v, want ErrConstraintViolation", err)
			}
		})
	}
	rows, _ := s.FetchSessions("", "")
	if len(rows) != 0 {
		t.Fatalf("invalid sessions leaked: %+v", rows)
	}
}

func TestFetchSessionsFilters(t *testing.T) {
	s := openTest(t)
	a := sessionRow("A")
	b := sessionRow("B")
	b.SessionPath = "/other"
	c := sessionRow("C")
	c.RepoRoot = "/repo/y"
	for _, r := range []SessionRow{a, b, c} {
		if err := s.UpsertSession(r); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := s.FetchSessions("", "")
	if len(all) != 3 {
		t.Fatalf("match-all = %d, want 3", len(all))
	}
	byRepo, _ := s.FetchSessions("/repo/x", "")
	if len(byRepo) != 2 {
		t.Fatalf("by repo = %+v", byRepo)
	}
	byPath, _ := s.FetchSessions("/repo/x", "/repo/x")
	if len(byPath) != 1 || byPath[0].ID != "A" {
		t.Fatalf("cwd match = %+v, want only A", byPath)
	}
	none, err := s.FetchSessions("/nope", "")
	if err != nil || len(none) != 0 {
		t.Fatalf("miss = %+v %v", none, err)
	}
}

func TestDeleteSession(t *testing.T) {
	s := openTest(t)
	if err := s.UpsertSession(sessionRow("A")); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(""); !errors.Is(err, ErrConstraintViolation) {
		t.Errorf("empty id err = %v", err)
	}
	if err := s.DeleteSession("A"); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.FetchSessions("", "")
	if len(rows) != 0 {
		t.Fatalf("rows after delete = %+v", rows)
	}
	if err := s.DeleteSession("ghost"); err != nil {
		t.Errorf("delete missing id must succeed quietly: %v", err)
	}
}

func TestPruneStaleIsAtomic(t *testing.T) {
	s := openTest(t)
	for _, id := range []string{"A", "B"} {
		if err := s.UpsertSession(sessionRow(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PruneStale([]string{"A", ""}); !errors.Is(err, ErrConstraintViolation) {
		t.Fatalf("empty id err = %v", err)
	}
	rows, _ := s.FetchSessions("", "")
	if len(rows) != 2 {
		t.Fatalf("failed prune must delete nothing, rows = %+v", rows)
	}
	if err := s.PruneStale([]string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	rows, _ = s.FetchSessions("", "")
	if len(rows) != 0 {
		t.Fatalf("rows after prune = %+v", rows)
	}
	if err := s.PruneStale(nil); err != nil {
		t.Errorf("empty prune = %v, want no-op", err)
	}
}
