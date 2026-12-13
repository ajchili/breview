package diffview

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/diff"
)

// Line wrapping: `w` toggles it. A diff line too long for the pane
// continues on extra rows (kind rowLine/rowPair with seg > 0) instead of
// being cut off. Breaks fall after spaces and punctuation where possible.
// Continuation rows are display-only: the cursor, search and comments
// treat a wrapped line as one line.

// splitWidths returns the widths of the left and right halves of a
// side-by-side row in a pane w cells wide (one cell is the divider).
func splitWidths(w int) (left, right int) {
	left = (w - 1) / 2
	return left, w - 1 - left
}

// expandTabs is the display text of a diff line.
func expandTabs(s string) string { return strings.ReplaceAll(s, "\t", "    ") }

// unifiedGutter is the line-number gutter of a unified row.
func unifiedGutter(l diff.Line) string {
	oldN, newN := "", ""
	if l.Old > 0 {
		oldN = fmt.Sprint(l.Old)
	}
	if l.New > 0 {
		newN = fmt.Sprint(l.New)
	}
	return fmt.Sprintf("%4s %4s ", oldN, newN)
}

// halfGutter is the line-number gutter of one side of a split row.
func halfGutter(l diff.Line, left bool) string {
	n := l.New
	if left {
		n = l.Old
	}
	return fmt.Sprintf("%4d ", n)
}

// breakAfter reports whether a line may wrap after r.
func breakAfter(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",;)]}>", r)
}

// wrapBreaks splits text into segments of at most w cells and returns the
// cell offset where each segment starts (the first is always 0). It
// prefers breaking after spaces and punctuation, and hard-breaks when a
// segment has no such spot.
func wrapBreaks(text string, w int) []int {
	starts := []int{0}
	if w <= 0 {
		return starts
	}
	start, pos, lastBreak := 0, 0, -1
	for _, r := range text {
		rw := ansi.StringWidth(string(r))
		if pos+rw-start > w && pos > start {
			next := pos
			if lastBreak > start {
				next = lastBreak
			}
			starts = append(starts, next)
			start, lastBreak = next, -1
		}
		pos += rw
		if breakAfter(r) {
			lastBreak = pos
		}
	}
	return starts
}

// segment returns cells [starts[k], starts[k+1]) of s (the rest of s for
// the last segment), keeping its styling.
func segment(s string, starts []int, k int) string {
	if k >= len(starts) {
		return ""
	}
	end := ansi.StringWidth(s)
	if k+1 < len(starts) {
		end = starts[k+1]
	}
	return ansi.Cut(s, starts[k], end)
}

// unifiedBreaks is where a unified line's code wraps in a pane w wide.
func unifiedBreaks(l diff.Line, w int) []int {
	return wrapBreaks(expandTabs(l.Text), w-ansi.StringWidth(unifiedGutter(l))-1)
}

// halfBreaks is where one side of a split row wraps (nil for a blank side).
func (m Model) halfBreaks(fi, hi, li, w int, left bool) []int {
	if li < 0 {
		return nil
	}
	l := m.files[fi].Hunks[hi].Lines[li]
	return wrapBreaks(expandTabs(l.Text), w-ansi.StringWidth(halfGutter(l, left))-1)
}

// segments is how many display rows a diff line row takes at the current
// width (1 unless wrapping is on).
func (m Model) segments(r row) int {
	if !m.wrap {
		return 1
	}
	w := m.diffWidth()
	switch r.kind {
	case rowLine:
		return len(unifiedBreaks(r.line, w))
	case rowPair:
		lw, rw := splitWidths(w)
		return max(1, len(m.halfBreaks(r.file, r.hunk, r.li, lw, true)), len(m.halfBreaks(r.file, r.hunk, r.li2, rw, false)))
	}
	return 1
}

// appendSegments adds a line row and its continuation rows.
func (m *Model) appendSegments(r row) {
	n := m.segments(r)
	for k := range n {
		r.seg = k
		m.rows = append(m.rows, r)
	}
}

// lineEnd is the index of the last display row of the line at row i.
func (m Model) lineEnd(i int) int {
	for i+1 < len(m.rows) && m.rows[i+1].seg > 0 {
		i++
	}
	return i
}

// lineStart is the index of the first display row of the line at row i.
func (m Model) lineStart(i int) int {
	for i > 0 && i < len(m.rows) && m.rows[i].seg > 0 {
		i--
	}
	return i
}

func (m *Model) toggleWrap() {
	m.wrap = !m.wrap
	m.status = "Line wrapping off"
	if m.wrap {
		m.status = "Line wrapping on"
	}
	m.rebuildKeepingCursor()
}

// Wrap reports whether line wrapping is on, so the choice can carry over
// to the next diff opened.
func (m Model) Wrap() bool { return m.wrap }
