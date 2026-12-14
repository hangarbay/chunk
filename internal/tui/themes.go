package tui

import (
	"fmt"
	"math"
	"sync"

	"github.com/charmbracelet/lipgloss"
	tint "github.com/lrstanley/bubbletint/v2"
)

// Theme is one named palette. Every color is semantic: a theme names the role
// it paints, and the renderer turns roles into styles. Themes are no longer
// hand-authored; each one is derived from a bubbletint tint so the catalog
// stays correct on palettes nobody picked colors for.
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
const DefaultTheme = "catppuccin_mocha"

// curatedTintIDs is the theme catalog: well-known bubbletint tints, dark and
// light, that cover the aesthetic range a diff reviewer needs. The picker
// lists these in registry (alphabetical) order.
var curatedTintIDs = []string{
	"atom_one_dark",
	"ayu_mirage",
	"carbonfox",
	"catppuccin_frappe",
	"catppuccin_latte",
	"catppuccin_macchiato",
	"catppuccin_mocha",
	"dracula_plus",
	"everforest_dark_med",
	"everforest_light_med",
	"gruvbox_dark",
	"gruvbox_light",
	"gruvbox_material_dark",
	"i_term_2_solarized_dark",
	"i_term_2_solarized_light",
	"kanagawa_lotus",
	"kanagawa_wave",
	"monokai_pro",
	"nord",
	"rose_pine",
	"tomorrow_night",
	"tokyo_night",
}

var (
	registryOnce sync.Once
	tintRegistry *tint.Registry
)

// tintCatalog builds the bubbletint registry backing the theme catalog.
func tintCatalog() *tint.Registry {
	registryOnce.Do(func() {
		tint.NewDefaultRegistry()
		fallback, _ := tint.GetTint(DefaultTheme)
		tints := make([]*tint.Tint, 0, len(curatedTintIDs))
		for _, id := range curatedTintIDs {
			if candidate, ok := tint.GetTint(id); ok {
				tints = append(tints, candidate)
			}
		}
		tintRegistry = tint.NewRegistry(fallback, tints...)
	})
	return tintRegistry
}

// ThemeNames lists the catalog in display order.
func ThemeNames() []string {
	return tintCatalog().TintIDs()
}

// themeByName resolves a catalog name through the tint registry, falling back
// to the default tint so unknown configuration never blanks the UI.
func themeByName(name string) Theme {
	catalog := tintCatalog()
	t, ok := catalog.GetTint(name)
	if !ok {
		t, _ = catalog.GetTint(DefaultTheme)
	}
	if t == nil {
		return themeFromTint(&tint.Tint{
			ID: DefaultTheme, Dark: true,
			Fg: &tint.Color{R: 0xE9, G: 0xE9, B: 0xF3, A: 0xFF},
			Bg: &tint.Color{R: 0x28, G: 0x2A, B: 0x36, A: 0xFF},
		})
	}
	return themeFromTint(t)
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

// themeFromTint derives the semantic roles from a tint's palette: chrome is
// the background stepped toward the foreground, washes blend the status hues
// into the background so they read on dark and light tints alike, and text
// roles take the tint's own ANSI variants.
func themeFromTint(t *tint.Tint) Theme {
	fg := colorOr(t.Fg, tint.Color{R: 0xE9, G: 0xE9, B: 0xF3})
	bg := colorOr(t.Bg, tint.Color{R: 0x28, G: 0x2A, B: 0x36})
	theme := Theme{
		Name:       t.ID,
		HeaderBg:   blend(bg, fg, 0.12),
		HeaderFg:   hex(fg),
		MetaBg:     hex(bg),
		MetaFg:     hex(colorOr(t.BrightBlack, fg)),
		FooterBg:   blend(bg, fg, 0.05),
		FooterFg:   hex(colorOr(t.BrightBlack, fg)),
		TrackFg:    hex(colorOr(t.BrightBlack, fg)),
		ThumbFg:    hex(fg),
		AddFg:      hex(colorOr(t.BrightGreen, colorOr(t.Green, fg))),
		AddBg:      blend(bg, colorOr(t.Green, fg), 0.24),
		DelFg:      hex(colorOr(t.BrightRed, colorOr(t.Red, fg))),
		DelBg:      blend(bg, colorOr(t.Red, fg), 0.24),
		HunkFg:     hex(colorOr(t.BrightYellow, colorOr(t.Yellow, fg))),
		HunkBg:     blend(bg, fg, 0.08),
		Accent:     hex(colorOr(t.BrightPurple, colorOr(t.Purple, fg))),
		HeaderAdd:  hex(colorOr(t.Green, colorOr(t.BrightGreen, fg))),
		HeaderDel:  hex(colorOr(t.Red, colorOr(t.BrightRed, fg))),
		PanelBg:    blend(bg, fg, 0.04),
		HoverBg:    blend(bg, fg, 0.16),
		NotedBg:    blend(bg, colorOr(t.Blue, fg), 0.30),
		SelectedBg: blend(bg, colorOr(t.BrightPurple, fg), 0.34),
	}
	return theme
}

// colorOr dereferences an optional tint color.
func colorOr(c *tint.Color, fallback tint.Color) tint.Color {
	if c == nil {
		return fallback
	}
	return *c
}

func hex(c tint.Color) lipgloss.Color {
	return lipgloss.Color(c.Hex())
}

// blend mixes from toward to in sRGB, returning the lipgloss color.
func blend(from, to tint.Color, amount float64) lipgloss.Color {
	mix := func(a, b uint8) uint8 {
		return uint8(math.Round(float64(a) + (float64(b)-float64(a))*amount))
	}
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", mix(from.R, to.R), mix(from.G, to.G), mix(from.B, to.B)))
}

// palette turns a theme into the reusable styles the renderer reads.
type palette struct {
	header   lipgloss.Style
	added    lipgloss.Style
	removed  lipgloss.Style
	meta     lipgloss.Style
	footer   lipgloss.Style
	brand    lipgloss.Style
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
	delBg    lipgloss.Color
}

func paletteFor(theme Theme) palette {
	var p palette
	p.header = lipgloss.NewStyle().Bold(true).Foreground(theme.HeaderFg).Background(theme.HeaderBg)
	p.added = lipgloss.NewStyle().Foreground(theme.AddFg).Background(theme.AddBg)
	p.removed = lipgloss.NewStyle().Foreground(theme.DelFg).Background(theme.DelBg)
	p.meta = lipgloss.NewStyle().Foreground(theme.MetaFg).Background(theme.MetaBg)
	p.footer = lipgloss.NewStyle().Foreground(theme.FooterFg).Background(theme.FooterBg)
	p.brand = lipgloss.NewStyle().Bold(true).Foreground(theme.FooterBg).Background(theme.Accent)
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
	p.delBg = theme.DelBg
	return p
}
