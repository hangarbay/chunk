package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestReviewModelQuit(t *testing.T) {
	model := reviewModel{}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	updatedModel, ok := updated.(reviewModel)
	if !ok || updatedModel.scroll != model.scroll {
		t.Fatal("quit changed review state")
	}
	if command == nil || command() != tea.Quit() {
		t.Fatal("q did not request quit")
	}
}

func TestReviewModelNoDiff(t *testing.T) {
	view := (reviewModel{noDiff: true, patch: "-old\n+new"}).View()
	if !strings.Contains(view, "Diff rendering disabled.") || strings.Contains(view, "-old") || strings.Contains(view, "+new") {
		t.Fatalf("diff should be disabled: %q", view)
	}
}

func TestReviewModelColoredDiff(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("diff --git a/file b/file\n-old\n+new\n context"), false)
	model.width = 60
	view := model.View()
	for _, text := range []string{"diff --git", "-old", "+new", "context", "q quit", "\x1b[48;2;72;42;50m", "\x1b[48;2;24;59;50m"} {
		if !strings.Contains(view, text) {
			t.Errorf("view missing %q: %q", text, view)
		}
	}
}

func TestReviewModelScrollsDiff(t *testing.T) {
	model := newReviewModel([]byte("one\ntwo\nthree\nfour\nfive\nsix"), false)
	model.width = 32
	model.height = 8
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	if model.scroll != 1 {
		t.Fatalf("scroll = %d, want 1", model.scroll)
	}
	view := model.View()
	if strings.Contains(view, "one") || !strings.Contains(view, "four") {
		t.Fatalf("view did not scroll by one line: %q", view)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp})
	model = updated.(reviewModel)
	if model.scroll != 0 {
		t.Fatalf("wheel up scroll = %d, want 0", model.scroll)
	}
}

func TestReviewModelScrollBoundsAndResize(t *testing.T) {
	model := newReviewModel([]byte("one\ntwo\nthree\nfour\nfive\nsix"), false)
	model.width = 32
	model.height = 8
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(reviewModel)
	if model.scroll != model.maxScroll() {
		t.Fatalf("scroll = %d, want maximum %d", model.scroll, model.maxScroll())
	}
	updated, _ = model.Update(tea.WindowSizeMsg{Width: 32, Height: 20})
	model = updated.(reviewModel)
	if model.scroll != 0 {
		t.Fatalf("scroll after resize = %d, want 0", model.scroll)
	}
}
