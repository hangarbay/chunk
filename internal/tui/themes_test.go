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
	want := []string{"charmtone-pantera", "gruvbox-dark", "keanu", "kitt", "rose-pine", "rose-pine-moon", "rose-pine-dawn"}
	if len(names) != len(want) {
		t.Fatalf("catalog = %v, want %v", names, want)
	}
	for index, name := range want {
		if names[index] != name {
			t.Fatalf("catalog position %d = %q, want %q", index, names[index], name)
		}
		if themeByName(name).Name != name {
			t.Fatalf("theme %q did not resolve", name)
		}
	}
	if themeByName("nonexistent").Name != DefaultTheme {
		t.Fatal("unknown theme did not fall back to the default")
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
	if model.preview != "gruvbox-dark" {
		t.Fatalf("picker preview after down = %q, want gruvbox-dark", model.preview)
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
	if model.showThemePicker || model.theme != "gruvbox-dark" || model.preview != "" {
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
