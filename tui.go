package main

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	headerStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F2F2F8")).Background(lipgloss.Color("#303047"))
	addedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#B8F1D7")).Background(lipgloss.Color("#183B32"))
	removedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFC0C8")).Background(lipgloss.Color("#482A32"))
	metaStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#B7B7C9")).Background(lipgloss.Color("#242432"))
	footerStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#A0A0B8")).Background(lipgloss.Color("#20202C"))
)

type reviewModel struct {
	patch  string
	lines  []string
	scroll int
	noDiff bool
	width  int
	height int
}

func newReviewModel(patch []byte, noDiff bool) reviewModel {
	text := strings.TrimSuffix(string(patch), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	return reviewModel{patch: string(patch), lines: lines, noDiff: noDiff}
}

func (m reviewModel) Init() tea.Cmd {
	return nil
}

func (m reviewModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyMsg:
		switch message.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			m.scrollBy(-1)
		case "down", "j":
			m.scrollBy(1)
		case "pgup":
			m.scrollBy(-m.pageSize())
		case "pgdown", " ":
			m.scrollBy(m.pageSize())
		case "home", "g":
			m.scroll = 0
		case "end", "G":
			m.scroll = m.maxScroll()
		}
	case tea.MouseMsg:
		switch message.Button {
		case tea.MouseButtonWheelUp:
			m.scrollBy(-3)
		case tea.MouseButtonWheelDown:
			m.scrollBy(3)
		}
	case tea.WindowSizeMsg:
		m.width = message.Width
		m.height = message.Height
		m.clampScroll()
	}
	return m, nil
}

func (m *reviewModel) scrollBy(delta int) {
	m.scroll += delta
	m.clampScroll()
}

func (m *reviewModel) clampScroll() {
	if m.scroll < 0 {
		m.scroll = 0
	}
	if m.scroll > m.maxScroll() {
		m.scroll = m.maxScroll()
	}
}

func (m reviewModel) pageSize() int {
	if m.height == 0 {
		return len(m.lines)
	}
	pageSize := m.height - 3
	if pageSize < 1 {
		return 1
	}
	return pageSize
}

func (m reviewModel) maxScroll() int {
	if m.noDiff {
		return 0
	}
	visibleLines := m.pageSize()
	if len(m.lines) <= visibleLines {
		return 0
	}
	return len(m.lines) - visibleLines
}

func (m reviewModel) View() string {
	var output strings.Builder
	if m.width < 1 {
		m.width = 80
	}
	output.WriteString(headerStyle.Width(m.width).Render(" CHUNK  Git diff review"))
	output.WriteByte('\n')
	if m.noDiff {
		output.WriteString(metaStyle.Width(m.width).Render("Diff rendering disabled."))
		output.WriteByte('\n')
	} else if len(m.lines) == 0 {
		output.WriteString(metaStyle.Width(m.width).Render("No changes to review."))
		output.WriteByte('\n')
	} else {
		for index := m.scroll; index < len(m.lines) && index < m.scroll+m.pageSize(); index++ {
			line := m.lines[index]
			style := metaStyle
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
				style = addedStyle
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
				style = removedStyle
			case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "diff --git"), strings.HasPrefix(line, "index "), strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "):
				style = headerStyle
			}
			output.WriteString(style.Width(m.width).MaxWidth(m.width).Render(line))
			output.WriteByte('\n')
		}
	}
	output.WriteString(footerStyle.Width(m.width).Render(scrollbar(m.scroll, m.maxScroll(), m.width)))
	output.WriteByte('\n')
	output.WriteString(footerStyle.Width(m.width).Render("↑/↓ or j/k scroll  ·  PgUp/PgDn page  ·  q quit"))
	return output.String()
}

func scrollbar(position, maximum, width int) string {
	if width < 1 {
		return ""
	}
	if maximum == 0 {
		return strings.Repeat("─", width)
	}
	thumbPosition := position * (width - 1) / maximum
	return strings.Repeat("─", thumbPosition) + "█" + strings.Repeat("─", width-thumbPosition-1)
}

func startTUI(patch []byte, noDiff bool) error {
	program := tea.NewProgram(newReviewModel(patch, noDiff), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := program.Run()
	return err
}
