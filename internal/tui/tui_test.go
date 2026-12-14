package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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

// Requirement: quitting stays available with q or Ctrl+C while a session
// pane (preferences or theme picker) is open.
func TestReviewModelQuitWhilePanesOpen(t *testing.T) {
	model := newReviewModel([]byte("-old\n+new"), false)
	model.showPrefs = true
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if command == nil || command() != tea.Quit() {
		t.Fatal("q did not quit from the preferences pane")
	}
	model = updated.(reviewModel)
	model.showThemePicker = true
	model.preview = ThemeNames()[1]
	updated, command = model.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if command == nil || command() != tea.Quit() {
		t.Fatal("ctrl+c did not quit from the theme picker")
	}
	_ = updated
}

func TestReviewModelNoDiff(t *testing.T) {
	view := newReviewModel([]byte("-old\n+new"), true).View()
	if !strings.Contains(view, "Diff rendering disabled.") || strings.Contains(view, "-old") || strings.Contains(view, "+new") {
		t.Fatalf("diff should be disabled: %q", view)
	}
}

func TestReviewModelOneFilenameHeaderPerFile(t *testing.T) {
	patch := "diff --git a/tui.go b/tui.go\nindex 1234567..abcdef0 100644\n--- a/tui.go\n+++ b/tui.go\n@@ -1 +1 @@\n-old\n+new\ndiff --git a/other.go b/other.go\nindex 1111111..2222222 100644\n--- a/other.go\n+++ b/other.go\n@@ -1 +1 @@\n-left\n+right"
	model := newReviewModel([]byte(patch), false)
	model.width = 120
	view := model.View()
	if strings.Count(view, " tui.go") != 2 || strings.Count(view, " other.go") != 1 {
		t.Fatalf("expected one header per file plus the pinned current-file header, got view: %q", view)
	}
	for _, plumbing := range []string{"diff --git", "index 1234567..abcdef0", "--- a/tui.go", "+++ b/tui.go"} {
		if strings.Contains(view, plumbing) {
			t.Fatalf("view should hide patch plumbing %q: %q", plumbing, view)
		}
	}
}

func TestReviewModelColoredDiff(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("diff --git a/file b/file\n-old\n+new\n context"), false)
	model.width = 99
	view := model.View()
	theme := themeByName(model.theme)
	for _, text := range []string{"file\x1b[0m", "old", "new", "context", "q quit", trueColorBg(theme.DelBg), trueColorBg(theme.AddBg)} {
		if !strings.Contains(view, text) {
			t.Errorf("view missing %q: %q", text, view)
		}
	}
}

// trueColorBg builds the CSI background sequence lipgloss paints a color
// with on a true-color terminal, so assertions follow the active tint
// instead of one hand-picked palette.
func trueColorBg(color lipgloss.Color) string {
	rendered := lipgloss.NewStyle().Background(color).Render("x")
	return rendered[:strings.Index(rendered, "x")]
}

func TestReviewModelHeaderRemainsFixedAndTracksVisibleFile(t *testing.T) {
	patch := "diff --git a/first.go b/first.go\n-old\n+new\ndiff --git a/second.go b/second.go\n-before\n+after\n+third\n+fourth\n+fifth\n+sixth\n+seventh\n+eighth\n+ninth\n+tenth\n"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 8
	initial := strings.Split(model.View(), "\n")
	if !strings.Contains(initial[0], "first.go") {
		t.Fatalf("initial header does not show the first file: %q", initial[0])
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(reviewModel)
	scrolled := strings.Split(model.View(), "\n")
	if !strings.Contains(scrolled[0], "second.go") {
		t.Fatalf("header did not track the file at the top of the viewport: %q", scrolled[0])
	}
	if len(initial) != len(scrolled) || len(scrolled) != model.height {
		t.Fatalf("header or footer moved the fixed layout: initial=%d scrolled=%d terminal=%d", len(initial), len(scrolled), model.height)
	}
}

func TestReviewModelFooterRemainsAtViewportBottom(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine"), false)
	model.width = 60
	model.height = 8
	initialRows := strings.Split(model.View(), "\n")
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(reviewModel)
	scrolledRows := strings.Split(model.View(), "\n")
	shortFooter := "j/k scroll · c comment · r refresh · q quit"
	if !strings.Contains(initialRows[len(initialRows)-1], shortFooter) || !strings.Contains(scrolledRows[len(scrolledRows)-1], shortFooter) {
		t.Fatalf("footer was not kept on the final viewport row: initial=%q scrolled=%q", initialRows, scrolledRows)
	}
	if len(initialRows) != len(scrolledRows) {
		t.Fatalf("viewport row count changed while scrolling: %d != %d", len(initialRows), len(scrolledRows))
	}
	if len(initialRows) != model.height {
		t.Fatalf("view rows = %d, want terminal height %d", len(initialRows), model.height)
	}
}

func TestReviewModelFooterBrandingChip(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("one\ntwo\nthree"), false)
	model.width = 90
	model.height = 8
	row := ansi.Strip(lastViewRow(t, model))
	if !strings.Contains(row, "chunk") {
		t.Fatalf("footer missing branding chip: %q", row)
	}
	if strings.Contains(row, "agent") {
		t.Fatalf("footer shows agent chip with no bridge bound: %q", ansi.Strip(row))
	}
	model.notice = "reload failed: not a git repository"
	row = ansi.Strip(lastViewRow(t, model))
	if !strings.Contains(row, " chunk ") || !strings.Contains(row, "reload failed") {
		t.Fatalf("notice state dropped the branding chip: %q", row)
	}
}

func TestReviewModelFooterAgentConnectionChip(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("one\ntwo\nthree"), false)
	model.width = 90
	model.height = 8
	model.agentBound = true
	model.agentWriter = true
	model.agentHarness = "crush"
	row := ansi.Strip(lastViewRow(t, model))
	if !strings.Contains(row, "chunk → crush") {
		t.Fatalf("footer missing harness chip: %q", row)
	}
	model.agentWriter = false
	row = ansi.Strip(lastViewRow(t, model))
	if !strings.Contains(row, "chunk ⇀ crush") {
		t.Fatalf("footer missing faint harness chip: %q", row)
	}
	model.agentBound = false
	row = lastViewRow(t, model)
	if strings.Contains(row, "agent") {
		t.Fatalf("agent chip survives unbind: %q", ansi.Strip(row))
	}
}

func TestReviewModelFooterChipsSurviveNarrowWidth(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	model := newReviewModel([]byte("one\ntwo\nthree"), false)
	model.width = 40
	model.height = 8
	model.agentBound = true
	model.agentWriter = true
	row := lastViewRow(t, model)
	stripped := ansi.Strip(row)
	if !strings.Contains(stripped, "chunk") || !strings.Contains(stripped, "→") {
		t.Fatalf("chips dropped before hints at narrow width: %q", stripped)
	}
	if ansi.StringWidth(row) > model.width {
		t.Fatalf("footer exceeds terminal width: %d", ansi.StringWidth(row))
	}
}

func TestReviewModelScrollsDiff(t *testing.T) {
	model := newReviewModel([]byte("one\ntwo\nthree\nfour\nfive\nsix\nseven\neight"), false)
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

func TestReviewModelLineNumbersAndPreferences(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file b/file\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 100
	model.height = 8
	view := model.View()
	if !strings.Contains(view, "1 old") || !strings.Contains(view, "1 new") || !strings.Contains(view, "│") {
		t.Fatalf("line-number gutter or right scrollbar missing: %q", view)
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	model = updated.(reviewModel)
	if strings.Contains(model.View(), "1 old") {
		t.Fatal("line number gutter remained after toggle")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(reviewModel)
	if !model.showPrefs || !strings.Contains(model.View(), "Preferences") || !strings.Contains(model.View(), "╭") {
		t.Fatal("preferences pane did not open")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.noDiff {
		t.Fatal("preferences pane did not toggle diff rendering")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.showPrefs || !strings.Contains(model.View(), "Diff rendering disabled.") {
		t.Fatal("preferences did not close or preserve the diff setting")
	}
}

func TestReviewModelStreamsFilesWithoutBlankPadding(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	patch := "diff --git a/first.go b/first.go\n-old\n+new\ndiff --git a/second.go b/second.go\n-before\n+after"
	model := newReviewModel([]byte(patch), false)
	model.width = 80
	model.height = 7
	model.scroll = model.files[0].end - 1
	view := model.View()
	if !strings.Contains(view, "new") || !strings.Contains(view, "second.go") || strings.Contains(view, "diff --git") || !strings.Contains(view, "before") {
		t.Fatalf("viewport did not continue into the next file: %q", view)
	}
	rows := strings.Split(view, "\n")
	for _, row := range rows[1 : len(rows)-1] {
		if strings.Contains(row, "\x1b[38;2;183;183;201;48;2;36;36;50m\x1b[0m") {
			t.Fatalf("diff stream inserted blank padding: %q", row)
		}
	}
}

func TestReviewModelRendersSharedLineNumberColumn(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -10,3 +20,3 @@\n context\n-deleted\n+added\n tail"
	model := newReviewModel([]byte(patch), false)
	model.width = 90
	view := model.View()
	for _, expected := range []string{"   20 context", "   11 deleted", "   21 added", "   22 tail"} {
		if !strings.Contains(view, expected) {
			t.Errorf("view missing %q: %q", expected, view)
		}
	}
	if strings.Contains(view, "10   20") || strings.Contains(view, "11   ") {
		t.Errorf("view still renders two line-number columns: %q", view)
	}
	p := model.pal()
	removed := p.removed.Render("   11 deleted")
	if !strings.Contains(view, removed) {
		t.Errorf("deleted row lost its removal color: %q", view)
	}
	added := p.added.Render("   21 added")
	if !strings.Contains(view, added) {
		t.Errorf("added row lost its addition color: %q", view)
	}
}

func TestReviewModelOmitsFileTree(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n-old\n+new"), false)
	model.width = 100
	model.height = 10
	wideView := model.View()
	model.width = 160
	widerView := model.View()
	if lipgloss.Width(wideView) != 100 || lipgloss.Width(widerView) != 160 {
		t.Fatalf("layout widths = %d and %d, want 100 and 160", lipgloss.Width(wideView), lipgloss.Width(widerView))
	}
	if lipgloss.Width(widerView)-lipgloss.Width(wideView) != 60 {
		t.Fatal("increasing terminal width did not expand the diff pane")
	}
	if strings.Contains(wideView, "Files (1)") || !strings.Contains(widerView, "file.go") {
		t.Fatal("file tree was not removed or diff is missing")
	}
}

func TestReviewModelCommentsAndReplies(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n@@ -1,3 +1,3 @@\n context\n-deleted\n+added\n tail"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	model.selectionStart = 3
	model.selectionEnd = 5
	model.selectionActive = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.composerActive {
		t.Fatal("Enter did not open the range comment composer")
	}
	for _, character := range "review both sides" {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if model.composerActive || len(model.notes) != 1 {
		t.Fatalf("comment was not saved: active=%v notes=%d", model.composerActive, len(model.notes))
	}
	note := model.notes[0]
	if note.oldStart != 2 || note.oldEnd != 3 || note.newStart != 2 || note.newEnd != 3 {
		t.Fatalf("multi-side range anchor incorrect: %#v", note)
	}
	if !strings.Contains(model.View(), "review both sides") {
		t.Fatal("saved inline comment was not rendered")
	}
	marks := markedRows(model)
	for _, index := range []int{note.start, note.start + 1, note.end} {
		if marks[index] != model.pal().noted {
			t.Fatalf("finalized row %d does not keep the range bar in the finalized color: %#v", index, marks)
		}
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.composerActive || len(model.notes) != 1 {
		t.Fatal("canceling composer changed comments or left the composer open")
	}
	model.scroll = note.start
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.composerActive || !strings.Contains(model.View(), "Refresh unavailable") {
		t.Fatalf("r on a just-saved comment must refresh, not reply: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if !model.composerActive || model.replyParent != note.id {
		t.Fatal("reply composer did not target parent note")
	}
	for _, character := range "follow up" {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 2 || model.notes[1].replyTo != note.id || model.notes[1].oldStart != note.oldStart || model.notes[1].newEnd != note.newEnd {
		t.Fatalf("reply lost parentage or anchor: %#v", model.notes)
	}
	if !strings.Contains(model.View(), "↳ follow up") {
		t.Fatalf("reply was not rendered inline: %q", model.View())
	}
}

func TestReviewModelMouseUsesRenderedRows(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	patch := "diff --git a/file.go b/file.go\nindex abc..def 100644\n--- a/file.go\n+++ b/file.go\n@@ -1,2 +1,3 @@\n context\n-old\n+new\n tail"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 12
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	model.viewTop = model.scroll
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	if model.selectionStart < 0 || !strings.HasPrefix(model.lines[model.selectionStart], " ") {
		t.Fatalf("screen row 2 should select the first context line: index=%d line=%q", model.selectionStart, model.lines[model.selectionStart])
	}
	if !model.selectionActive {
		t.Fatal("click should leave the row selected")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	model = updated.(reviewModel)
	if !model.composerActive {
		t.Fatal("c should open the composer on the selected row")
	}
}

func TestReviewModelSelectsRenderedDiffRowAfterPreamble(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\nindex abc..def 100644\n--- a/file.go\n+++ b/file.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 90
	model.height = 8
	model.scroll = 1
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	if model.selectionStart != 5 || !strings.HasPrefix(model.lines[model.selectionStart], "-") {
		t.Fatalf("click selected patch index %d (%q), want deleted diff row index 5", model.selectionStart, model.lines[model.selectionStart])
	}
}

func TestReviewModelClickSelectsRenderedDiffRow(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 100
	model.height = 10
	model.scroll = 1
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	if model.selectionStart != 2 || model.selectionEnd != 2 || !model.selectionActive {
		t.Fatalf("press did not select exactly one diff row: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: 2})
	model = updated.(reviewModel)
	if model.selectionActive || model.composerActive {
		t.Fatalf("single-line click should deselect without opening the composer: %#v", model)
	}
}

func TestReviewModelDragCommentsAtEndOfSelection(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n@@ -1,3 +1,3 @@\n first\n second\n-third\n+fourth\n fifth"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 14
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: 4})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: 4})
	model = updated.(reviewModel)
	if !model.composerActive || model.selectionStart != 2 || model.selectionEnd != 4 {
		t.Fatalf("drag did not open composer on range: %#v", model)
	}
	for _, character := range "end anchor" {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	rows := strings.Split(model.View(), "\n")
	commentRow, thirdRow := -1, -1
	for index, row := range rows {
		if strings.Contains(row, "end anchor") {
			commentRow = index
		}
		if strings.Contains(row, "third") {
			thirdRow = index
		}
	}
	if commentRow < 0 || thirdRow < 0 || commentRow <= thirdRow {
		t.Fatalf("comment should render after the last selected line: comment=%d last=%d rows=%q", commentRow, thirdRow, rows)
	}
}

func TestReviewModelRowsNeverWrapPastViewport(t *testing.T) {
	long := "+" + strings.Repeat("word ", 120)
	patch := "diff --git a/file.go b/file.go\n@@ -1 +1 @@\n" + long + "\n context"
	model := newReviewModel([]byte(patch), false)
	model.width = 80
	model.height = 12
	model.selectionStart = 2
	model.selectionEnd = 2
	model.selectionActive = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	for _, character := range strings.Repeat("note body ", 40) {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("rendered view used %d physical rows, want terminal height %d", len(rows), model.height)
	}
	for index, row := range rows {
		if lipgloss.Width(row) > model.width {
			t.Fatalf("row %d exceeds terminal width: %d columns", index, lipgloss.Width(row))
		}
	}
}

func TestReviewModelComposerOverlaysDiff(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n@@ -1,4 +1,4 @@\n first\n second\n-third\n+fourth\n fifth"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: 4})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: 4})
	model = updated.(reviewModel)
	if !model.composerActive {
		t.Fatalf("drag release did not open the composer: %#v", model)
	}
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("overlay must keep the full terminal height, got %d rows", len(rows))
	}
	if !strings.Contains(strings.Join(rows[:4], "\n"), "second") {
		t.Fatal("diff rows above the modal must stay visible while composing")
	}
	modalSeen := false
	for _, row := range rows {
		if strings.Contains(row, "Add comment") {
			modalSeen = true
		}
	}
	if !modalSeen {
		t.Fatal("composer modal was not rendered")
	}
	selectionVisible := false
	for index, row := range rows {
		if index < 4 && strings.Contains(row, "▌") {
			selectionVisible = true
		}
	}
	if !selectionVisible {
		t.Fatal("selection highlight must stay visible while composing")
	}
}

func TestReviewModelFinalizedRangesCannotMerge(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n@@ -1,5 +1,5 @@\n first\n second\n-third\n+fourth\n fifth"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: 4})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: 4})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 1 || model.selectionActive || model.selectedNote != model.notes[0].id {
		t.Fatalf("save must finalize the range and focus the thread: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 6})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: 3})
	model = updated.(reviewModel)
	if model.selectionStart != 5 || model.selectionEnd != 5 {
		t.Fatalf("drag must stop adjacent to finalized rows: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	if model.selectionActive || model.selectedNote != model.notes[0].id {
		t.Fatalf("press on a finalized row must focus the thread, not select: %#v", model)
	}
}

func TestReviewModelFocusedCommentDeletion(t *testing.T) {
	patch := "diff --git a/file.go b/file.go\n@@ -1,4 +1,4 @@\n first\n second\n-third\n+fourth"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	model.selectionStart = 2
	model.selectionEnd = 4
	model.selectionActive = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.composerActive || !strings.Contains(model.View(), "Refresh unavailable") {
		t.Fatalf("r on a just-saved comment must refresh, not reply: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.threadActionsActive {
		t.Fatal("enter on the selected comment must open the actions modal")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 2 {
		t.Fatalf("comment and reply not saved: %#v", model.notes)
	}
	thread := model.notes[0]
	for index := thread.start; index <= thread.end; index++ {
		if markedRows(model)[index] != model.pal().noted {
			t.Fatalf("reply must keep the anchored range bar: row %d marks %#v", index, markedRows(model))
		}
	}
	if !strings.Contains(model.View(), "d delete") {
		t.Fatal("focused comment must show the delete hint")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	model = updated.(reviewModel)
	if len(model.notes) != 0 || model.selectedNote != "" {
		t.Fatalf("delete must remove the thread and its replies: notes=%d focus=%q", len(model.notes), model.selectedNote)
	}
	if len(markedRows(model)) != 0 {
		t.Fatal("deleting the comment must lift the finalized range bar")
	}
}

func TestReviewModelPreferencesOverlaysDiff(t *testing.T) {
	patch := " one\n two\n three\n four\n five\n six\n seven\n eight"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(reviewModel)
	rows := strings.Split(model.View(), "\n")
	if len(rows) != model.height {
		t.Fatalf("preferences overlay changed row count: %d", len(rows))
	}
	if !strings.Contains(model.View(), "Preferences") {
		t.Fatal("preferences modal missing")
	}
	if !strings.Contains(strings.Join(rows[:4], "\n"), "one") {
		t.Fatal("diff rows must stay visible behind the preferences modal")
	}
}

func TestReviewModelFillsViewportAcrossPreambleHeavyFiles(t *testing.T) {
	var patch strings.Builder
	for index := 0; index < 8; index++ {
		fmt.Fprintf(&patch, "diff --git a/file%d.go b/file%d.go\nindex abc..def 100644\n--- a/file%d.go\n+++ b/file%d.go\n@@ -1 +1 @@\n+added %d\n", index, index, index, index, index)
	}
	model := newReviewModel([]byte(strings.TrimSuffix(patch.String(), "\n")), false)
	model.width = 80
	model.height = 12
	visible := strings.Split(model.View(), "\n")
	if len(visible) != model.height {
		t.Fatalf("view rows = %d, want %d", len(visible), model.height)
	}
	for index := 1; index < model.height-1; index++ {
		if strings.TrimSpace(stripANSI(visible[index])) == "" {
			t.Fatalf("viewport row %d is blank padding at scroll 0: %q", index, visible[index])
		}
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(reviewModel)
	ended := strings.Split(model.View(), "\n")
	for index := 1; index < model.height-1; index++ {
		if strings.TrimSpace(stripANSI(ended[index])) == "" {
			t.Fatalf("viewport row %d is blank padding at max scroll %d: %q", index, model.scroll, ended[index])
		}
	}
}

func stripANSI(value string) string {
	var out strings.Builder
	inEscape := false
	for _, character := range value {
		switch {
		case inEscape:
			if character == 'm' {
				inEscape = false
			}
		case character == '\x1b':
			inEscape = true
		default:
			out.WriteRune(character)
		}
	}
	return out.String()
}

// markedRows reports the background each range-bar-marked row is painted with.
func markedRows(model reviewModel) map[int]lipgloss.Color {
	marks := map[int]lipgloss.Color{}
	for index, line := range model.lines {
		if _, bg, ok := model.rowMark(index); ok && isDiffContentLine(line) {
			marks[index] = bg
		}
	}
	return marks
}

func TestReviewModelRowHoverCoversFullRowWidth(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 100
	model.scroll = 1
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonNone, Action: tea.MouseActionMotion, X: 5, Y: 2})
	model = updated.(reviewModel)
	if model.hoveredRow != 2 {
		t.Fatalf("line-number gutter hover did not activate the diff row: %d", model.hoveredRow)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonNone, Action: tea.MouseActionMotion, X: 99, Y: 2})
	model = updated.(reviewModel)
	if model.hoveredRow != 2 {
		t.Fatalf("trailing blank area hover did not activate the diff row: %d", model.hoveredRow)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 3, Y: 2})
	model = updated.(reviewModel)
	if model.selectionStart != 2 || model.selectionEnd != 2 {
		t.Fatalf("gutter click did not select row: %#v", model)
	}
}

func TestReviewModelRejectsClickOutsideDiffRows(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n@@ -1 +1 @@\n-old\n+new\n context"), false)
	model.width = 90
	model.height = 8
	for _, mouseY := range []int{0, 7} {
		updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: mouseY})
		model = updated.(reviewModel)
		if model.selectionActive {
			t.Fatalf("non-diff row y=%d began selection at %d", mouseY, model.selectionStart)
		}
	}
}

func TestReviewModelPointerSelectsDeletedAndAddedRange(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 100
	model.height = 10
	for index, line := range model.lines {
		if strings.HasPrefix(line, "@@") {
			model.scroll = index
			break
		}
	}
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 2})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: 3})
	model = updated.(reviewModel)
	if !model.composerActive || model.selectionStart != 2 || model.selectionEnd != 3 {
		t.Fatalf("mouse drag did not select deleted/added rows: %#v", model)
	}
}

func TestReviewModelComposerCancelsWithoutSaving(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n-old\n+new"), false)
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	model = updated.(reviewModel)
	for _, character := range "discard" {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.composerActive || len(model.notes) != 0 {
		t.Fatal("canceling a comment composer persisted a note")
	}
	if model.selectionActive {
		t.Fatal("canceling a comment composer left the selection highlighted")
	}
}

func TestReviewModelRootAndUntrackedFilesVisible(t *testing.T) {
	patch := "diff --git a/README.md b/README.md\nnew file mode 100644\nindex 0000000..1234567\n--- /dev/null\n+++ b/README.md\n@@ -0,0 +1,2 @@\n+first line\n+second line\ndiff --git a/tui.go b/tui.go\nindex 1234567..abcdef0 100644\n--- a/tui.go\n+++ b/tui.go\n@@ -1 +1 @@\n-old\n+new"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 20
	view := model.View()
	if !strings.Contains(view, "README.md") || !strings.Contains(view, "first line") || !strings.Contains(view, "second line") || !strings.Contains(view, "tui.go") {
		t.Fatalf("root untracked file or following file missing: %q", view)
	}
	if strings.Count(view, "README.md") != 2 {
		t.Fatalf("README should have one pinned header and one file header: %q", view)
	}
}

func TestReviewModelCurrentFileSummary(t *testing.T) {
	patch := "diff --git a/first.go b/first.go\n--- a/first.go\n+++ b/first.go\n@@ -1 +1,2 @@\n-old\n+new\n+extra\ndiff --git a/second.go b/second.go\n--- a/second.go\n+++ b/second.go\n@@ -1 +1 @@\n-before\n+after\n"
	model := newReviewModel([]byte(patch), false)
	model.width = 120
	model.height = 12
	view := model.View()
	headerRow := strings.TrimRight(ansi.Strip(strings.Split(view, "\n")[0]), " ")
	if strings.Contains(view, "Files (2)") || !strings.HasPrefix(headerRow, " first.go") || !strings.HasSuffix(headerRow, "+2 -1") {
		t.Fatalf("view should contain diff header without file tree: %q", view)
	}
	model.scroll = model.files[1].start
	model.viewTop = model.scroll
	model.updateCurrentFile()
	view = model.View()
	headerRow = strings.TrimRight(ansi.Strip(strings.Split(view, "\n")[0]), " ")
	if !strings.HasPrefix(headerRow, " second.go") || !strings.HasSuffix(headerRow, "+1 -1") {
		t.Fatalf("header did not follow current file while scrolling: %q", view)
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

func reviewedModelWithComment(t *testing.T, body string) reviewModel {
	t.Helper()
	patch := "diff --git a/file.go b/file.go\n@@ -1,5 +1,5 @@\n first\n second\n-third\n+fourth\n fifth"
	model := newReviewModel([]byte(patch), false)
	model.width = 100
	model.height = 16
	model.scroll = 1
	model.viewTop = 1
	model.selectionStart = 2
	model.selectionEnd = 4
	model.selectionActive = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	for _, character := range body {
		updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{character}})
		model = updated.(reviewModel)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 1 {
		t.Fatalf("seed comment was not saved: %#v", model.notes)
	}
	return model
}

func TestReviewModelClickCommentOpensActionsModal(t *testing.T) {
	model := reviewedModelWithComment(t, "x")
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	if !model.threadActionsActive || model.selectedNote != "note-1" {
		t.Fatalf("clicking a finalized comment must focus the thread and open the actions modal: %#v", model)
	}
	view := model.View()
	for _, text := range []string{"Comment L3-L5", "Edit (e)", "Reply (r)", "Delete (d)", "Esc close"} {
		if !strings.Contains(view, text) {
			t.Fatalf("actions modal missing %q: %q", text, view)
		}
	}
	rows := strings.Split(view, "\n")
	if len(rows) != model.height {
		t.Fatalf("actions modal changed row count: %d", len(rows))
	}
	if !strings.Contains(strings.Join(rows[:3], "\n"), "first") {
		t.Fatal("diff rows must stay visible behind the actions modal")
	}
	if lipgloss.Width(model.threadActionsView()) >= lipgloss.Width(model.commentComposerView()) {
		t.Fatal("actions modal must be visibly narrower than the comment composer")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.threadActionsActive || model.threadFocused || model.selectedNote != "" {
		t.Fatal("escape must close the actions modal and clear thread focus")
	}
	if !strings.Contains(model.View(), "r refresh") {
		t.Fatalf("closing the actions modal must restore the refresh hint: %q", model.View())
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 5})
	model = updated.(reviewModel)
	if !model.threadActionsActive || model.selectedNote != "note-1" {
		t.Fatalf("clicking a saved note row must open its actions modal: %#v", model)
	}
}

func TestReviewModelThreadActionsModalEdit(t *testing.T) {
	model := reviewedModelWithComment(t, "x")
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 2 {
		t.Fatalf("seed reply was not saved: %#v", model.notes)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	if !strings.Contains(model.View(), "1 reply") {
		t.Fatalf("actions modal must summarize the thread: %q", model.View())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	model = updated.(reviewModel)
	if !model.composerActive || model.editingNoteID != "note-1" || model.noteDraft != "x" {
		t.Fatalf("edit must prefill the composer with the body: %#v", model)
	}
	if !strings.Contains(model.View(), "Edit comment") {
		t.Fatal("composer must be titled as an edit")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if model.notes[0].body != "xz" || model.notes[0].start != 2 || model.notes[0].end != 4 || len(model.notes) != 2 {
		t.Fatalf("edit must update the body in place and keep anchor and replies: %#v", model.notes)
	}
	if !strings.Contains(model.View(), "xz") {
		t.Fatal("rendered note row must show the edited body")
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if model.notes[0].body != "xz" {
		t.Fatalf("an empty draft must discard the edit and keep the original body: %#v", model.notes[0])
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a', 'b', 'c'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.notes[0].body != "xz" || model.editingNoteID != "" {
		t.Fatalf("canceling an edit must discard changes: %#v", model.notes[0])
	}
}

func TestReviewModelThreadActionsModalKeyboard(t *testing.T) {
	model := reviewedModelWithComment(t, "note")
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.threadActionsActive {
		t.Fatal("enter on a focused comment must open the actions modal")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	if model.threadAction != 1 {
		t.Fatalf("down must move the focused action: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.composerActive || model.replyParent != "note-1" {
		t.Fatalf("enter must run the focused action: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !model.threadActionsActive {
		t.Fatal("enter must reopen the actions modal")
	}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	model = updated.(reviewModel)
	if model.threadActionsActive || command != nil {
		t.Fatal("q must close the actions modal without quitting")
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	if !model.threadActionsActive {
		t.Fatal("clicking the comment must reopen the actions modal after focus was cleared")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	model = updated.(reviewModel)
	if len(model.notes) != 0 || model.threadActionsActive {
		t.Fatalf("d in the modal must delete the thread: notes=%d modal=%t", len(model.notes), model.threadActionsActive)
	}
	if len(markedRows(model)) != 0 {
		t.Fatal("deleting from the modal must lift the finalized range bar")
	}
}

func TestReviewModelThreadActionsModalMouseActions(t *testing.T) {
	model := reviewedModelWithComment(t, "keep")
	updated, _ := model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 50, Y: 8})
	model = updated.(reviewModel)
	if !model.composerActive || model.replyParent != "note-1" || model.threadActionsActive {
		t.Fatalf("clicking the Reply action row must open the reply composer: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if len(model.notes) != 2 {
		t.Fatalf("reply from the modal was not saved: %#v", model.notes)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 5, Y: 15})
	model = updated.(reviewModel)
	if model.threadActionsActive || len(model.notes) != 2 {
		t.Fatalf("clicking outside the modal must dismiss it unchanged: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 50, Y: 9})
	model = updated.(reviewModel)
	if len(model.notes) != 0 || model.threadActionsActive || model.selectedNote != "" {
		t.Fatalf("clicking the Delete action row must remove the thread and its replies: notes=%d modal=%t focus=%q", len(model.notes), model.threadActionsActive, model.selectedNote)
	}
	if len(markedRows(model)) != 0 {
		t.Fatal("deleting from the modal must lift the finalized range bar")
	}
}

func TestReviewModelFooterReplyHintsOnlyWhenFocused(t *testing.T) {
	model := newReviewModel([]byte("diff --git a/file.go b/file.go\n@@ -1 +1 @@\n-old\n+new"), false)
	model.width = 80
	model.height = 12
	view := model.View()
	if !strings.Contains(view, "r refresh") || strings.Contains(view, "r reply") {
		t.Fatalf("default footer must advertise refresh, not reply: %q", view)
	}
	model.selectionStart = 2
	model.selectionEnd = 3
	model.selectionActive = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model = updated.(reviewModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	model = updated.(reviewModel)
	if strings.Contains(model.View(), "r reply") || strings.Contains(model.View(), "d delete") {
		t.Fatalf("a just-saved comment must not advertise reply or delete: %q", model.View())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(reviewModel)
	if !strings.Contains(model.View(), "r reply") || !strings.Contains(model.View(), "d delete") {
		t.Fatalf("focused thread must advertise reply and delete: %q", model.View())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if !model.composerActive || model.replyParent != "note-1" {
		t.Fatalf("r on a focused thread must reply, not refresh: %#v", model)
	}
}

func TestReviewModelUnfocusedThreadKeepsRefreshAndDeleteSafe(t *testing.T) {
	model := reviewedModelWithComment(t, "keep")
	model.scroll = model.notes[0].start
	model.reload = func() ([]byte, error) {
		return []byte("diff --git a/file.go b/file.go\n@@ -1,5 +1,5 @@\n first\n second\n-third\n+fourth\n fifth"), nil
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	model = updated.(reviewModel)
	if len(model.notes) != 1 {
		t.Fatalf("d without an activated thread must not delete a comment: %#v", model.notes)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if model.composerActive || model.replyParent != "" {
		t.Fatalf("r without an activated thread must refresh: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 20, Y: 3})
	model = updated.(reviewModel)
	if !model.threadFocused || !model.threadActionsActive {
		t.Fatalf("clicking a comment must focus its thread and open the actions modal: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(reviewModel)
	if model.threadFocused || model.selectedNote != "" {
		t.Fatalf("escape must clear thread focus: %#v", model)
	}
	if !strings.Contains(model.View(), "r refresh") {
		t.Fatalf("refresh hint must return after focus is cleared: %q", model.View())
	}
}

func TestReviewModelRefreshReloadsSourceAndReconcilesNotes(t *testing.T) {
	patchA := "diff --git a/one.go b/one.go\n-old\n+new\ndiff --git a/two.go b/two.go\n-gone\n+back"
	model := newReviewModel([]byte(patchA), false)
	model.width = 80
	model.height = 12
	model.notes = []reviewNote{
		{id: "note-1", filePath: "one.go", start: 1, end: 2, body: "keep"},
		{id: "note-2", filePath: "two.go", start: 4, end: 5, body: "drop"},
		{id: "note-3", filePath: "two.go", start: 4, end: 5, body: "orphan", replyTo: "note-2"},
	}
	model.reload = func() ([]byte, error) { return []byte("diff --git a/one.go b/one.go\n-old\n+new\n+more"), nil }
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if len(model.notes) != 1 || model.notes[0].id != "note-1" {
		t.Fatalf("refresh must keep compatible threads and drop the rest: %#v", model.notes)
	}
	view := model.View()
	if !strings.Contains(view, "more") || strings.Contains(view, "two.go") || strings.Contains(view, "drop") {
		t.Fatalf("refresh did not swap the content: %q", view)
	}
}

func TestReviewModelRefreshNotices(t *testing.T) {
	model := newReviewModel([]byte("-old\n+new"), false)
	model.width = 80
	model.height = 10
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if !strings.Contains(model.View(), "Refresh unavailable") || len(model.lines) != 2 {
		t.Fatalf("piped input must report refresh unavailable: %q", model.View())
	}
	model.reload = func() ([]byte, error) { return nil, fmt.Errorf("git exploded") }
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	model = updated.(reviewModel)
	if !strings.Contains(model.View(), "Refresh failed: git exploded") || len(model.lines) != 2 {
		t.Fatalf("reload failure must be reported without altering the view: %q", model.View())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(reviewModel)
	if strings.Contains(model.View(), "Refresh failed") {
		t.Fatal("refresh notice must clear on the next key")
	}
}

func lastViewRow(t *testing.T, m reviewModel) string {
	t.Helper()
	rows := strings.Split(strings.TrimRight(m.View(), "\n"), "\n")
	return rows[len(rows)-1]
}
