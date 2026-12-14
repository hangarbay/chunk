package tui

import (
	"path/filepath"
	"testing"

	"github.com/hangarbay/chunk/internal/store"
)

func openPrefStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "chunk.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestPreferencesPersistOnToggle(t *testing.T) {
	st := openPrefStore(t)
	m := newReviewModel([]byte("diff"), false)
	m.attachStore(st)

	m.togglePreference(0)
	m.togglePreference(1)
	m.togglePreference(3)

	rows, err := st.FetchPreferences(store.ScopeGlobal, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	if got[prefLineNumbers] != "false" {
		t.Errorf("line_numbers = %q, want false", got[prefLineNumbers])
	}
	if got[prefNoDiff] != "true" {
		t.Errorf("no_diff = %q, want true", got[prefNoDiff])
	}
	if got[prefMotion] != "true" {
		t.Errorf("motion_effects = %q, want true", got[prefMotion])
	}
}

func TestAutoPassesDefaultOnAndPersistOff(t *testing.T) {
	st := openPrefStore(t)
	m := newReviewModel([]byte("diff"), false)
	m.attachStore(st)
	// a live review pairs and refreshes without being told to
	m.autoConnect, m.autoRefresh = true, true

	m.togglePreference(4)
	m.togglePreference(5)

	rows, err := st.FetchPreferences(store.ScopeGlobal, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Key] = r.Value
	}
	if got[prefAutoConnect] != "false" || got[prefAutoRefresh] != "false" {
		t.Fatalf("auto passes not persisted: %+v", got)
	}
	// the next launch restores the user's refusal
	second := newReviewModel([]byte("diff"), false)
	second.attachStore(st)
	if second.autoConnect || second.autoRefresh {
		t.Fatalf("saved refusal not restored: connect=%v refresh=%v", second.autoConnect, second.autoRefresh)
	}
	if second.Init() != nil {
		t.Fatal("a model that refuses both passes must not schedule the heartbeat")
	}
}

func TestPreferencesPersistOnThemeApply(t *testing.T) {
	st := openPrefStore(t)
	m := newReviewModel([]byte("diff"), false)
	m.attachStore(st)

	names := ThemeNames()
	if len(names) < 2 {
		t.Skip("theme catalog too small")
	}
	next := names[1]
	m.theme = next
	m.savePref(prefTheme, next)

	rows, _ := st.FetchPreferences(store.ScopeGlobal, "")
	found := false
	for _, r := range rows {
		if r.Key == prefTheme && r.Value == next {
			found = true
		}
	}
	if !found {
		t.Fatalf("theme not stored: %+v", rows)
	}
}

func TestStoredPreferencesLoadOnAttach(t *testing.T) {
	st := openPrefStore(t)
	theme := ThemeNames()[1]
	if err := st.SavePreferences([]store.PreferenceRow{
		{Scope: store.ScopeGlobal, Key: prefLineNumbers, Value: "false", UpdatedAt: "t"},
		{Scope: store.ScopeGlobal, Key: prefTheme, Value: theme, UpdatedAt: "t"},
		{Scope: store.ScopeGlobal, Key: prefMotion, Value: "false", UpdatedAt: "t"},
	}); err != nil {
		t.Fatal(err)
	}
	m := newReviewModel([]byte("diff"), false)
	m.attachStore(st)
	if m.lineNumber {
		t.Error("stored line_numbers=false not applied")
	}
	if m.theme != theme {
		t.Errorf("stored theme not applied: %q", m.theme)
	}
	if m.motionOn {
		t.Error("stored motion_effects=false not applied")
	}
}

func TestStoredPreferencesIgnoreUnknown(t *testing.T) {
	st := openPrefStore(t)
	if err := st.SavePreferences([]store.PreferenceRow{
		{Scope: store.ScopeGlobal, Key: prefTheme, Value: "not_a_theme", UpdatedAt: "t"},
		{Scope: store.ScopeGlobal, Key: prefLineNumbers, Value: "yes-please", UpdatedAt: "t"},
	}); err != nil {
		t.Fatal(err)
	}
	m := newReviewModel([]byte("diff"), false)
	m.attachStore(st)
	if m.theme != DefaultTheme {
		t.Errorf("unknown theme must not apply: %q", m.theme)
	}
	if !m.lineNumber {
		t.Error("unparseable bool must keep default")
	}
}

func TestCLINoDiffWinsOverStore(t *testing.T) {
	st := openPrefStore(t)
	if err := st.SavePreferences([]store.PreferenceRow{
		{Scope: store.ScopeGlobal, Key: prefNoDiff, Value: "false", UpdatedAt: "t"},
	}); err != nil {
		t.Fatal(err)
	}
	m := newReviewModel([]byte("diff"), true)
	m.attachStore(st)
	if !m.noDiff {
		t.Error("explicit --no-diff must survive stored false")
	}
}

func TestModelWithoutStoreStaysEphemeral(t *testing.T) {
	m := newReviewModel([]byte("diff"), false)
	before := m.notice
	m.togglePreference(0)
	m.savePref(prefTheme, "some_theme")
	if m.notice != before {
		t.Fatalf("storeless model must not error: %q", m.notice)
	}
	if m.lineNumber {
		t.Fatal("toggle lost in storeless model")
	}
}
