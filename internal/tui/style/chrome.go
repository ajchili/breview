package style

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Screen chrome shared by the views: a title bar with the breview badge,
// rules, section headings, pills and key hints, so every screen looks
// like part of the same app.

var (
	brandStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Black).Background(lipgloss.Cyan)
	keyStyle     = lipgloss.NewStyle().Bold(true)
	sectionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.BrightCyan)
)

// Brand is the " breview " badge that starts every title bar.
func Brand() string { return brandStyle.Render(" breview ") }

// Rule is a dim line w cells wide.
func Rule(w int) string { return Dim(strings.Repeat("─", max(w, 1))) }

// TitleBar lays out a screen's top line: the badge and left, then right
// against the edge. left is truncated to keep right; if the screen is too
// narrow for both, right is dropped.
func TitleBar(left, right string, w int) string {
	left = Brand() + "  " + left
	if right != "" {
		right += " "
	}
	if avail := w - lipgloss.Width(right) - 1; lipgloss.Width(left) > avail {
		if avail < lipgloss.Width(Brand())+12 {
			right = ""
		} else {
			left = ansi.Truncate(left, avail, "…")
		}
	}
	gap := max(1, w-lipgloss.Width(left)-lipgloss.Width(right))
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, max(w, 1), "")
}

// Section is a heading followed by a dim rule to the edge: "Checks ────".
func Section(title string, w int) string {
	return sectionStyle.Render(title) + " " + Rule(w-ansi.StringWidth(title)-1)
}

// Pill renders text on a background, padded by a space each side.
func Pill(text string, fg, bg color.Color) string {
	st := lipgloss.NewStyle().Bold(true).Background(bg)
	if fg != nil {
		st = st.Foreground(fg)
	}
	return st.Render(" " + text + " ")
}

// SubtleBG is a background a shade off the terminal's: for the selected
// row, the shown tab, labels.
func SubtleBG(dark bool) color.Color {
	if dark {
		return lipgloss.Color("236")
	}
	return lipgloss.Color("254")
}

// RaisedBG is a step further from the terminal's background than SubtleBG.
func RaisedBG(dark bool) color.Color {
	if dark {
		return lipgloss.Color("238")
	}
	return lipgloss.Color("252")
}

// KeyHints renders key/label pairs: the key bright, its label dim.
func KeyHints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, keyStyle.Render(pairs[i])+" "+Dim(pairs[i+1]))
	}
	return " " + strings.Join(parts, "  ")
}

// Hints styles a help line written as "key label · key label · …" the way
// KeyHints does.
func Hints(s string) string {
	var pairs []string
	for _, part := range strings.Split(s, " · ") {
		k, label, _ := strings.Cut(strings.TrimSpace(part), " ")
		pairs = append(pairs, k, label)
	}
	return KeyHints(pairs...)
}
