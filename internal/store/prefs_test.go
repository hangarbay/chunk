package store

import (
	"errors"
	"testing"
)

func TestPreferencesUpsertScoped(t *testing.T) {
	s := openTest(t)
	save := []PreferenceRow{
		{Scope: ScopeGlobal, Key: "theme", Value: "catppuccin_mocha", UpdatedAt: "t1"},
		{Scope: ScopeRepository, RepoRoot: "/repo/x", Key: "theme", Value: "gruvbox", UpdatedAt: "t1"},
	}
	if err := s.SavePreferences(save); err != nil {
		t.Fatal(err)
	}
	global, _ := s.FetchPreferences(ScopeGlobal, "")
	if len(global) != 1 || global[0].Value != "catppuccin_mocha" {
		t.Fatalf("global = %+v", global)
	}
	repo, _ := s.FetchPreferences(ScopeRepository, "/repo/x")
	if len(repo) != 1 || repo[0].Value != "gruvbox" || repo[0].RepoRoot != "/repo/x" {
		t.Fatalf("repo = %+v", repo)
	}
}

func TestPreferencesSameKeyScopesCoexist(t *testing.T) {
	s := openTest(t)
	err := s.SavePreferences([]PreferenceRow{
		{Scope: ScopeGlobal, Key: "theme", Value: "one", UpdatedAt: "t"},
		{Scope: ScopeRepository, RepoRoot: "/a", Key: "theme", Value: "two", UpdatedAt: "t"},
		{Scope: ScopeRepository, RepoRoot: "/b", Key: "theme", Value: "three", UpdatedAt: "t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.FetchPreferences(ScopeRepository, "/a")
	b, _ := s.FetchPreferences(ScopeRepository, "/b")
	g, _ := s.FetchPreferences(ScopeGlobal, "")
	if len(a) != 1 || a[0].Value != "two" {
		t.Fatalf("repo /a = %+v", a)
	}
	if len(b) != 1 || b[0].Value != "three" {
		t.Fatalf("repo /b = %+v", b)
	}
	if len(g) != 1 || g[0].Value != "one" {
		t.Fatalf("global = %+v", g)
	}
}

func TestPreferencesUpsertReplacesValue(t *testing.T) {
	s := openTest(t)
	if err := s.SavePreferences([]PreferenceRow{{Scope: ScopeGlobal, Key: "theme", Value: "a", UpdatedAt: "t1"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePreferences([]PreferenceRow{{Scope: ScopeGlobal, Key: "theme", Value: "b", UpdatedAt: "t2"}}); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.FetchPreferences(ScopeGlobal, "")
	if len(rows) != 1 || rows[0].Value != "b" || rows[0].UpdatedAt != "t2" {
		t.Fatalf("upsert lost: %+v", rows)
	}
}

func TestPreferencesValidation(t *testing.T) {
	s := openTest(t)
	cases := []struct {
		name string
		row  PreferenceRow
	}{
		{"empty key", PreferenceRow{Scope: ScopeGlobal, UpdatedAt: "t"}},
		{"empty updated", PreferenceRow{Scope: ScopeGlobal, Key: "k", Value: "v"}},
		{"bad scope", PreferenceRow{Scope: "workspace", Key: "k", Value: "v", UpdatedAt: "t"}},
		{"repo without root", PreferenceRow{Scope: ScopeRepository, Key: "k", Value: "v", UpdatedAt: "t"}},
		{"global with root", PreferenceRow{Scope: ScopeGlobal, RepoRoot: "/x", Key: "k", Value: "v", UpdatedAt: "t"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := s.SavePreferences([]PreferenceRow{c.row}); !errors.Is(err, ErrConstraintViolation) {
				t.Errorf("err = %v, want ErrConstraintViolation", err)
			}
		})
	}
}

func TestPreferencesBatchAtomicity(t *testing.T) {
	s := openTest(t)
	bad := []PreferenceRow{
		{Scope: ScopeGlobal, Key: "theme", Value: "nord", UpdatedAt: "t"},
		{Scope: ScopeRepository, Key: "layout", Value: "split", UpdatedAt: "t"},
	}
	if err := s.SavePreferences(bad); !errors.Is(err, ErrConstraintViolation) {
		t.Fatalf("err = %v", err)
	}
	rows, _ := s.FetchPreferences(ScopeGlobal, "")
	if len(rows) != 0 {
		t.Fatalf("failed batch leaked: %+v", rows)
	}
	if err := s.SavePreferences(nil); err != nil {
		t.Errorf("empty batch = %v, want no-op", err)
	}
}

func TestFetchPreferencesBadScope(t *testing.T) {
	s := openTest(t)
	if _, err := s.FetchPreferences("nope", ""); !errors.Is(err, ErrConstraintViolation) {
		t.Errorf("err = %v, want ErrConstraintViolation", err)
	}
}

func TestFetchPreferencesOrderAndRepoNarrowing(t *testing.T) {
	s := openTest(t)
	err := s.SavePreferences([]PreferenceRow{
		{Scope: ScopeRepository, RepoRoot: "/z", Key: "theme", Value: "z-theme", UpdatedAt: "t"},
		{Scope: ScopeRepository, RepoRoot: "/a", Key: "theme", Value: "a-theme", UpdatedAt: "t"},
		{Scope: ScopeRepository, RepoRoot: "/a", Key: "layout", Value: "split", UpdatedAt: "t"},
	})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := s.FetchPreferences(ScopeRepository, "")
	if len(all) != 3 {
		t.Fatalf("unfiltered = %+v", all)
	}
	if all[0].RepoRoot != "/a" || all[0].Key != "layout" || all[2].RepoRoot != "/z" {
		t.Fatalf("order = %+v", all)
	}
	narrow, _ := s.FetchPreferences(ScopeRepository, "/a")
	if len(narrow) != 2 {
		t.Fatalf("narrowed = %+v", narrow)
	}
}
