package tui

import (
	"strconv"
	"time"

	"github.com/hangarbay/chunk/internal/store"
)

const (
	prefLineNumbers = "line_numbers"
	prefNoDiff      = "no_diff"
	prefTheme       = "theme"
	prefMotion      = "motion_effects"
	prefAutoConnect = "auto_connect"
	prefAutoRefresh = "auto_refresh"
)

func (m *reviewModel) attachStore(st *store.Store) {
	m.persist = func(key, value string) error {
		return st.SavePreferences([]store.PreferenceRow{{
			Scope:     store.ScopeGlobal,
			Key:       key,
			Value:     value,
			UpdatedAt: time.Now().Format(time.RFC3339),
		}})
	}
	rows, err := st.FetchPreferences(store.ScopeGlobal, "")
	if err != nil {
		return
	}
	for _, row := range rows {
		switch row.Key {
		case prefLineNumbers:
			if v, err := strconv.ParseBool(row.Value); err == nil {
				m.lineNumber = v
			}
		case prefNoDiff:
			if v, err := strconv.ParseBool(row.Value); err == nil && !m.noDiff {
				m.noDiff = v
			}
		case prefMotion:
			if v, err := strconv.ParseBool(row.Value); err == nil {
				m.motionOn = v
			}
		case prefAutoConnect:
			if v, err := strconv.ParseBool(row.Value); err == nil {
				m.autoConnect = v
			}
		case prefAutoRefresh:
			if v, err := strconv.ParseBool(row.Value); err == nil {
				m.autoRefresh = v
			}
		case prefTheme:
			if knownTheme(row.Value) {
				m.theme = row.Value
			}
		}
	}
}

func (m *reviewModel) savePref(key, value string) {
	if m.persist == nil {
		return
	}
	if err := m.persist(key, value); err != nil {
		m.notice = "preferences not saved: " + err.Error()
	}
}

func knownTheme(name string) bool {
	for _, candidate := range ThemeNames() {
		if candidate == name {
			return true
		}
	}
	return false
}
