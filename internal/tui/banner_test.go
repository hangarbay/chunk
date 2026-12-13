package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

const bannerPatch = "diff --git a/file.go b/file.go\nindex abc..def 100644\n--- a/file.go\n+++ b/file.go\n@@ -1,4 +1,4 @@\n context\n-old\n+new\n tail"

func bannerModel(t *testing.T) reviewModel {
	t.Helper()
	model := newReviewModel([]byte(bannerPatch), false)
	model.width, model.height = 80, 20
	model.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	model = updated.(reviewModel)
	if !model.composerActive {
		t.Fatal("c must open the composer")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h', 'i'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 1 {
		t.Fatalf("the comment must save: notes=%d", len(model.notes))
	}
	return model
}

// Requirement: pending notes raise the bottom chunk banner.
func TestReviewModelBannerFlagsPendingNotes(t *testing.T) {
	model := bannerModel(t)
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("banner must keep the view at terminal height: %d rows", len(rows))
	}
	if !strings.Contains(rows[model.height-1], "chunk") || !strings.Contains(rows[model.height-1], "1 note pending") {
		t.Fatalf("the last row must be the pending-notes banner, got %q", rows[model.height-1])
	}
	if !strings.Contains(rows[model.height-2], "quit") {
		t.Fatal("the contextual footer must stay above the banner")
	}
}

// Requirement: no notes, no banner row.
func TestReviewModelBannerHiddenWithoutNotes(t *testing.T) {
	model := newReviewModel([]byte(bannerPatch), false)
	model.width, model.height = 80, 20
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("view must fill the terminal height: %d rows", len(rows))
	}
	if strings.Contains(model.View(), "pending") {
		t.Fatal("no banner may render while no notes are pending")
	}
	if !strings.Contains(rows[model.height-1], "quit") {
		t.Fatal("the footer must own the last row without pending notes")
	}
}

// Requirement: the viewport shrinks by exactly one row while shown, and the
// banner lifts when the thread is deleted.
func TestReviewModelBannerShrinksViewportAndLifts(t *testing.T) {
	model := bannerModel(t)
	if model.pageSize() != model.height-3 {
		t.Fatalf("the banner must cost exactly one content row: pageSize=%d", model.pageSize())
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	model = updated.(reviewModel)
	if len(model.notes) != 0 {
		t.Fatalf("d must delete the focused thread: notes=%d", len(model.notes))
	}
	if model.pageSize() != model.height-2 {
		t.Fatal("deleting the last note must restore the full viewport")
	}
	if strings.Contains(model.View(), "pending") {
		t.Fatal("the banner must disappear with the last pending note")
	}
}

// Requirement: overlays stay clear of the banner row.
func TestReviewModelModalStaysAboveBanner(t *testing.T) {
	model := bannerModel(t)
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(reviewModel)
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("the preferences modal must not change the row count: %d", len(rows))
	}
	if !strings.Contains(rows[model.height-1], "note pending") {
		t.Fatalf("the banner must survive under modals, got %q", rows[model.height-1])
	}
	if strings.Contains(strings.Join(rows[model.height-3:], "\n"), "Preferences") {
		t.Fatal("modal content must not spill into the footer or banner rows")
	}
}
