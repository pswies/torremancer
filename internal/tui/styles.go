package tui

import (
	"charm.land/lipgloss/v2"
)

// styles holds every style the view uses. Colours are chosen for the
// terminal's background; with NoColor every style is plain.
type styles struct {
	border lipgloss.Style
	// dialogBorder draws the border of dialogs, never of panes.
	dialogBorder lipgloss.Style
	title        lipgloss.Style
	titleDim     lipgloss.Style
	cursor       lipgloss.Style
	dim          lipgloss.Style
	ok           lipgloss.Style
	bad          lipgloss.Style
	warn         lipgloss.Style
	accent       lipgloss.Style
	key          lipgloss.Style
	notice       lipgloss.Style
	errText      lipgloss.Style
	selected     lipgloss.Style
}

func newStyles(dark, noColor bool) styles {
	if noColor {
		return styles{}
	}
	ld := lipgloss.LightDark(dark)
	c := func(light, darkHex string) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(ld(lipgloss.Color(light), lipgloss.Color(darkHex)))
	}
	return styles{
		border:       c("#9a9a9a", "#5c5c5c"),
		dialogBorder: c("#4f6480", "#8aa0bd"),
		title:        lipgloss.NewStyle().Bold(true),
		titleDim:     c("#6b6b6b", "#8a8a8a"),
		cursor:       lipgloss.NewStyle().Reverse(true),
		dim:          c("#8a8a8a", "#6e6e6e"),
		ok:           c("#1d7f32", "#6cc47c"),
		bad:          c("#b3261e", "#ef6f6c"),
		warn:         c("#946200", "#e6b450"),
		accent:       c("#0b5cad", "#7ab8f5"),
		key:          c("#0b5cad", "#7ab8f5").Bold(true),
		notice:       c("#1d7f32", "#6cc47c"),
		errText:      c("#b3261e", "#ef6f6c"),
		selected:     c("#0b5cad", "#7ab8f5").Bold(true),
	}
}
