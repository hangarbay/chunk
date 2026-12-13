package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestThemeCatalog(t *testing.T) {
	names := ThemeNames()
	if len(names) < 12 {
		t.Fatalf("bubbletint catalog feels too small: %d themes", len(names))
	}
	found := false
	for index, name := range names {
		if name == DefaultTheme {
			found = true
			if themeIndex(name) != index {
				t.Fatalf("themeIndex(%q) = %d, want %d", name, themeIndex(name), index)
			}
		}
		if themeByName(name).Name != name {
			t.Fatalf("tint %q did not resolve", name)
		}
	}
	if !found {
		t.Fatalf("catalog %v does not include the default theme %q", names, DefaultTheme)
	}
	if themeByName("nonexistent").Name != DefaultTheme {
		t.Fatalf("unknown theme did not fall back to the default: %q", themeByName("nonexistent").Name)
	}
}

func pressKeys(t *testing.T, model reviewModel, keys ...string) reviewModel {
	t.Helper()
	for _, key := range keys {
		updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
		model = updated.(reviewModel)
	}
	return model
}

func TestThemePreviewAppliesAndReverts(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	names := ThemeNames()
	next := names[(themeIndex(DefaultTheme)+1)%len(names)]
	model := newReviewModel([]byte("diff --git a/f.go b/f.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 90
	model.height = 12
	defaultView := model.View()
	model = pressKeys(t, model, "/", "j", "j")
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.showThemePicker {
		t.Fatalf("enter on the theme row did not open the picker layer: %+v", model)
	}
	if !strings.Contains(ansi.Strip(model.View()), "Themes") {
		t.Fatal("picker layer title missing")
	}
	if !strings.Contains(ansi.Strip(model.View()), "current") {
		t.Fatal("picker does not mark the applied theme current")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	model = updated.(reviewModel)
	if model.preview != next {
		t.Fatalf("picker preview after down = %q, want %q", model.preview, next)
	}
	if model.View() == defaultView {
		t.Fatal("theme preview did not change the rendering")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEscape})
	model = updated.(reviewModel)
	if model.showThemePicker || model.theme != DefaultTheme || model.preview != "" {
		t.Fatalf("escape did not cancel and revert: picker=%v theme=%q preview=%q", model.showThemePicker, model.theme, model.preview)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEscape})
	model = updated.(reviewModel)
	if model.View() != defaultView {
		t.Fatal("escape did not restore the applied theme rendering")
	}
	model = pressKeys(t, model, "/")
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.showThemePicker {
		t.Fatal("re-entering the theme row did not reopen the picker")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyDown})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if model.showThemePicker || model.theme != next || model.preview != "" {
		t.Fatalf("enter did not apply the preview: picker=%v theme=%q preview=%q", model.showThemePicker, model.theme, model.preview)
	}
}

func TestEveryThemeRendersWithoutPanic(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	model := newReviewModel([]byte("diff --git a/f.go b/f.go\n@@ -1 +1,2 @@\n context\n-old\n+new"), false)
	model.width = 80
	model.height = 10
	for _, name := range ThemeNames() {
		model.theme = name
		view := model.View()
		if !strings.Contains(view, "new") {
			t.Fatalf("theme %q dropped diff content", name)
		}
		model.composerActive = true
		if !strings.Contains(model.View(), "Add comment") {
			t.Fatalf("theme %q did not render the composer", name)
		}
		model.composerActive = false
	}
}
