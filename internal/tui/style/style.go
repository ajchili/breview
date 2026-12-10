// Package style holds rendering helpers shared by the TUI views.
package style

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// Faint renders s in st with the faint attribute on everything but spaces.
//
// Some terminals (macOS Terminal) dim a faint cell's background as well as
// its text, so faint spaces show as black blocks. Bubble Tea redraws only
// changed cells and often clears blank runs with erase sequences instead,
// so the blocks appear in seemingly random patches. Leaving spaces
// un-faint keeps blank cells on the terminal's own background.
func Faint(st lipgloss.Style, s string) string {
	if s == "" {
		return ""
	}
	faint, plain := st.Faint(true), st.Faint(false)
	var b strings.Builder
	start := 0
	isSpace := s[0] == ' '
	flush := func(end int) {
		if isSpace {
			b.WriteString(plain.Render(s[start:end]))
		} else {
			b.WriteString(faint.Render(s[start:end]))
		}
	}
	for i := 1; i < len(s); i++ {
		if sp := s[i] == ' '; sp != isSpace {
			flush(i)
			start, isSpace = i, sp
		}
	}
	flush(len(s))
	return b.String()
}

// Dim renders s faint (see Faint).
func Dim(s string) string { return Faint(lipgloss.NewStyle(), s) }
