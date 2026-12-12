package tui

import "github.com/charmbracelet/lipgloss"

// Theme is one named palette. Every color is semantic: a theme names the role
// it paints, and the renderer turns roles into styles, so palettes stay
// interchangeable the way Crush themes are.
type Theme struct {
	Name string
	// Header chrome: the pinned file bar.
	HeaderBg lipgloss.Color
	HeaderFg lipgloss.Color
	// Metadata text: composer info, note threads, preference rows.
	MetaBg lipgloss.Color
	MetaFg lipgloss.Color
	// Footer and scrollbar chrome.
	FooterBg lipgloss.Color
	FooterFg lipgloss.Color
	TrackFg  lipgloss.Color
	ThumbFg  lipgloss.Color
	// Diff washes.
	AddFg  lipgloss.Color
	AddBg  lipgloss.Color
	DelFg  lipgloss.Color
	DelBg  lipgloss.Color
	HunkFg lipgloss.Color
	HunkBg lipgloss.Color
	// Accent: focus borders, titles, and highlights share one hue.
	Accent    lipgloss.Color
	HeaderAdd lipgloss.Color
	HeaderDel lipgloss.Color
	// Modal surfaces.
	PanelBg lipgloss.Color
	// Row states over diff rows.
	HoverBg    lipgloss.Color
	NotedBg    lipgloss.Color
	SelectedBg lipgloss.Color
}

// DefaultTheme is the theme used when nothing is configured.
const DefaultTheme = "charmtone-pantera"

// builtinThemes is the catalog in display order. The palettes follow Crush's
// themes: Charmtone Pantera, Gruvbox Dark, Keanu, KITT, and the three Rosé
// Pine variants.
func builtinThemes() []Theme {
	return []Theme{
		{
			Name:       "charmtone-pantera",
			HeaderBg:   "#303047",
			HeaderFg:   "#F2F2F8",
			MetaBg:     "#242432",
			MetaFg:     "#B7B7C9",
			FooterBg:   "#20202C",
			FooterFg:   "#A0A0B8",
			TrackFg:    "#3E3E55",
			ThumbFg:    "#B7B7C9",
			AddFg:      "#B8F1D7",
			AddBg:      "#183B32",
			DelFg:      "#FFC0C8",
			DelBg:      "#482A32",
			HunkFg:     "#8B75FF",
			HunkBg:     "#2D2C36",
			Accent:     "#8B75FF",
			HeaderAdd:  "#12C78F",
			HeaderDel:  "#D36C64",
			PanelBg:    "#20202C",
			HoverBg:    "#3A3A50",
			NotedBg:    "#2E4361",
			SelectedBg: "#483D70",
		},
		{
			Name:       "gruvbox-dark",
			HeaderBg:   "#3c3836",
			HeaderFg:   "#ebdbb2",
			MetaBg:     "#282828",
			MetaFg:     "#a89984",
			FooterBg:   "#1d2021",
			FooterFg:   "#928374",
			TrackFg:    "#504945",
			ThumbFg:    "#a89984",
			AddFg:      "#b8bb26",
			AddBg:      "#38442a",
			DelFg:      "#fb4934",
			DelBg:      "#4a3028",
			HunkFg:     "#d79921",
			HunkBg:     "#3c3836",
			Accent:     "#d3869b",
			HeaderAdd:  "#b8bb26",
			HeaderDel:  "#fb4934",
			PanelBg:    "#282828",
			HoverBg:    "#3c3836",
			NotedBg:    "#3a4a4d",
			SelectedBg: "#504945",
		},
		{
			Name:       "keanu",
			HeaderBg:   "#0e2415",
			HeaderFg:   "#00ff41",
			MetaBg:     "#000000",
			MetaFg:     "#00d447",
			FooterBg:   "#001507",
			FooterFg:   "#00a838",
			TrackFg:    "#183c22",
			ThumbFg:    "#00d447",
			AddFg:      "#7dffa6",
			AddBg:      "#0e3a1c",
			DelFg:      "#ff7a7a",
			DelBg:      "#4a1616",
			HunkFg:     "#c8ff4d",
			HunkBg:     "#0e2415",
			Accent:     "#00ff41",
			HeaderAdd:  "#00ff41",
			HeaderDel:  "#ff5252",
			PanelBg:    "#000000",
			HoverBg:    "#0e2415",
			NotedBg:    "#123c33",
			SelectedBg: "#24572f",
		},
		{
			Name:       "kitt",
			HeaderBg:   "#35151c",
			HeaderFg:   "#f7f4f2",
			MetaBg:     "#080609",
			MetaFg:     "#d0c2c2",
			FooterBg:   "#1e1015",
			FooterFg:   "#a18989",
			TrackFg:    "#3a1a20",
			ThumbFg:    "#ffbf47",
			AddFg:      "#8aefb4",
			AddBg:      "#10291d",
			DelFg:      "#ff7777",
			DelBg:      "#391319",
			HunkFg:     "#ffbf47",
			HunkBg:     "#35151c",
			Accent:     "#ff3535",
			HeaderAdd:  "#6ee5a4",
			HeaderDel:  "#ff4545",
			PanelBg:    "#080609",
			HoverBg:    "#1e1015",
			NotedBg:    "#4a2020",
			SelectedBg: "#592028",
		},
		{
			Name:       "rose-pine",
			HeaderBg:   "#2f2d3b",
			HeaderFg:   "#e0def4",
			MetaBg:     "#1f1d2e",
			MetaFg:     "#908caa",
			FooterBg:   "#191724",
			FooterFg:   "#6e6a86",
			TrackFg:    "#3f3d4c",
			ThumbFg:    "#908caa",
			AddFg:      "#9ccfd8",
			AddBg:      "#20303c",
			DelFg:      "#eb6f92",
			DelBg:      "#3a2431",
			HunkFg:     "#c4a7e7",
			HunkBg:     "#2f2d3b",
			Accent:     "#c4a7e7",
			HeaderAdd:  "#9ccfd8",
			HeaderDel:  "#eb6f92",
			PanelBg:    "#191724",
			HoverBg:    "#2a2837",
			NotedBg:    "#24384a",
			SelectedBg: "#3f3d4c",
		},
		{
			Name:       "rose-pine-moon",
			HeaderBg:   "#38364b",
			HeaderFg:   "#e0def4",
			MetaBg:     "#2a2740",
			MetaFg:     "#908caa",
			FooterBg:   "#232136",
			FooterFg:   "#6e6a86",
			TrackFg:    "#47455a",
			ThumbFg:    "#908caa",
			AddFg:      "#9ccfd8",
			AddBg:      "#2a3f4e",
			DelFg:      "#ebbcba",
			DelBg:      "#45283b",
			HunkFg:     "#c4a7e7",
			HunkBg:     "#38364b",
			Accent:     "#c4a7e7",
			HeaderAdd:  "#9ccfd8",
			HeaderDel:  "#eb6f92",
			PanelBg:    "#232136",
			HoverBg:    "#2c2a40",
			NotedBg:    "#2d4453",
			SelectedBg: "#47455a",
		},
		{
			Name:       "rose-pine-dawn",
			HeaderBg:   "#dfdad9",
			HeaderFg:   "#575279",
			MetaBg:     "#f2e9e1",
			MetaFg:     "#9893a5",
			FooterBg:   "#faf4ed",
			FooterFg:   "#9893a5",
			TrackFg:    "#cecacd",
			ThumbFg:    "#9893a5",
			AddFg:      "#56949f",
			AddBg:      "#dbeae9",
			DelFg:      "#b4637a",
			DelBg:      "#f2dede",
			HunkFg:     "#907aa9",
			HunkBg:     "#dfdad9",
			Accent:     "#907aa9",
			HeaderAdd:  "#56949f",
			HeaderDel:  "#b4637a",
			PanelBg:    "#faf4ed",
			HoverBg:    "#f2e9e1",
			NotedBg:    "#d5e5e2",
			SelectedBg: "#cecacd",
		},
	}
}

// ThemeNames lists the catalog in display order.
func ThemeNames() []string {
	var names []string
	for _, theme := range builtinThemes() {
		names = append(names, theme.Name)
	}
	return names
}

// themeByName resolves a catalog name, falling back to the default theme so
// unknown configuration never blanks the UI.
func themeByName(name string) Theme {
	for _, theme := range builtinThemes() {
		if theme.Name == name {
			return theme
		}
	}
	return builtinThemes()[0]
}

// themeIndex locates a catalog name, defaulting to the first entry.
func themeIndex(name string) int {
	for index, candidate := range ThemeNames() {
		if candidate == name {
			return index
		}
	}
	return 0
}

// palette turns a theme into the reusable styles the renderer reads.
type palette struct {
	header   lipgloss.Style
	added    lipgloss.Style
	removed  lipgloss.Style
	meta     lipgloss.Style
	footer   lipgloss.Style
	hunk     lipgloss.Style
	track    lipgloss.Style
	thumb    lipgloss.Style
	pill     lipgloss.Style
	addsStat lipgloss.Style
	delsStat lipgloss.Style
	gap      lipgloss.Style
	accent   lipgloss.Color
	headerFg lipgloss.Color
	metaBg   lipgloss.Color
	PanelBg  lipgloss.Color
	hover    lipgloss.Color
	noted    lipgloss.Color
	selected lipgloss.Color
}

func paletteFor(theme Theme) palette {
	var p palette
	p.header = lipgloss.NewStyle().Bold(true).Foreground(theme.HeaderFg).Background(theme.HeaderBg)
	p.added = lipgloss.NewStyle().Foreground(theme.AddFg).Background(theme.AddBg)
	p.removed = lipgloss.NewStyle().Foreground(theme.DelFg).Background(theme.DelBg)
	p.meta = lipgloss.NewStyle().Foreground(theme.MetaFg).Background(theme.MetaBg)
	p.footer = lipgloss.NewStyle().Foreground(theme.FooterFg).Background(theme.FooterBg)
	p.hunk = lipgloss.NewStyle().Foreground(theme.HunkFg).Background(theme.HunkBg)
	p.track = lipgloss.NewStyle().Foreground(theme.TrackFg).Background(theme.PanelBg)
	p.thumb = lipgloss.NewStyle().Bold(true).Foreground(theme.ThumbFg).Background(theme.PanelBg)
	p.pill = lipgloss.NewStyle().Bold(true).Foreground(theme.Accent)
	p.addsStat = lipgloss.NewStyle().Bold(true).Foreground(theme.HeaderAdd).Background(theme.HeaderBg)
	p.delsStat = lipgloss.NewStyle().Bold(true).Foreground(theme.HeaderDel).Background(theme.HeaderBg)
	p.gap = lipgloss.NewStyle().Background(theme.HeaderBg)
	p.accent = theme.Accent
	p.headerFg = theme.HeaderFg
	p.metaBg = theme.MetaBg
	p.PanelBg = theme.PanelBg
	p.hover = theme.HoverBg
	p.noted = theme.NotedBg
	p.selected = theme.SelectedBg
	return p
}
