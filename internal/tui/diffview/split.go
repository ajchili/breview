package diffview

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/tui/style"
)

// Side-by-side layout: `s` toggles it. Each rowPair shows the old version
// of a line on the left and the new one on the right. A run of removed
// lines is paired row by row with the added lines that follow it;
// unchanged lines appear on both sides.

// minSplitWidth is the narrowest diff pane that still leaves each side a
// usable amount of code. Below it the view falls back to unified.
const minSplitWidth = 100

// splitActive reports whether rows are laid out side by side right now.
func (m Model) splitActive() bool {
	return m.split && m.diffWidth() >= minSplitWidth
}

// Split reports whether the user chose the side-by-side layout, so the
// choice can carry over to the next diff opened.
func (m Model) Split() bool { return m.split }

// pairLines pairs a hunk's lines for side-by-side display. Each pair holds
// line indices; -1 means that side is blank.
func pairLines(lines []diff.Line) [][2]int {
	var out [][2]int
	for i := 0; i < len(lines); {
		if lines[i].Kind == diff.Context {
			out = append(out, [2]int{i, i})
			i++
			continue
		}
		j := i
		for j < len(lines) && lines[j].Kind == diff.Del {
			j++
		}
		k := j
		for k < len(lines) && lines[k].Kind == diff.Add {
			k++
		}
		dels, adds := j-i, k-j
		for x := range max(dels, adds) {
			p := [2]int{-1, -1}
			if x < dels {
				p[0] = i + x
			}
			if x < adds {
				p[1] = j + x
			}
			out = append(out, p)
		}
		i = k
	}
	return out
}

// rowLines returns the hunk line indices a row shows (none for non-line
// rows), so the cursor can follow a line across layout changes.
func rowLines(r row) []int {
	switch r.kind {
	case rowLine:
		return []int{r.li}
	case rowPair:
		var out []int
		for _, li := range [2]int{r.li, r.li2} {
			if li >= 0 {
				out = append(out, li)
			}
		}
		return out
	}
	return nil
}

// sameSpot reports whether two rows show the same place in the diff.
func sameSpot(a, b row) bool {
	if a.file != b.file {
		return false
	}
	al, bl := rowLines(a), rowLines(b)
	if len(al) > 0 && len(bl) > 0 {
		if a.hunk != b.hunk {
			return false
		}
		for _, x := range al {
			for _, y := range bl {
				if x == y {
					return true
				}
			}
		}
		return false
	}
	return a.kind == b.kind && a.hunk == b.hunk && a.li == b.li && a.thread == b.thread
}

func (m *Model) toggleSplit() {
	if !m.split && m.diffWidth() < minSplitWidth {
		m.status = fmt.Sprintf("Side-by-side needs a diff pane at least %d columns wide (t hides the file tree)", minSplitWidth)
		return
	}
	m.split = !m.split
	m.status = ""
	m.rebuildKeepingCursor()
}

// renderPair renders a side-by-side row: old | new.
func (m Model) renderPair(r row, w int, selected bool) string {
	half, rest := splitWidths(w)
	lp, ls := m.renderHalf(r.file, r.hunk, r.li, half, true, r.seg)
	rp, rs := m.renderHalf(r.file, r.hunk, r.li2, rest, false, r.seg)
	if selected {
		return cursorSty.Render(pad(lp, half) + "│" + pad(rp, rest))
	}
	return ls + style.Dim("│") + rs
}

// renderHalf renders one side of a pair, padded to exactly w cells. The
// gutter shows the old line number on the left and the new one on the
// right. With wrapping on, seg picks the wrapped segment to show; a side
// with fewer segments than its partner is blank on the extra rows.
func (m Model) renderHalf(fi, hi, li, w int, left bool, seg int) (plain, styled string) {
	var breaks []int
	if m.wrap {
		breaks = m.halfBreaks(fi, hi, li, w, left)
		if seg >= len(breaks) {
			li = -1
		}
	}
	if li < 0 {
		blank := strings.Repeat(" ", w)
		return blank, blank
	}
	f := m.files[fi]
	l := f.Hunks[hi].Lines[li]
	mark := " "
	markStyle := lipgloss.NewStyle()
	switch l.Kind {
	case diff.Add:
		mark, markStyle = "+", addStyle
	case diff.Del:
		mark, markStyle = "-", delStyle
	}
	bg := m.lineBG(l.Kind)
	if bg != nil {
		markStyle = markStyle.Background(bg)
	}
	text := expandTabs(l.Text)
	gutter := halfGutter(l, left)
	code := m.highlighted(fi, hi, li, text)
	if m.wrap {
		text, code = segment(text, breaks, seg), segment(code, breaks, seg)
		if seg > 0 { // continuation: no line number or mark
			gutter, mark = strings.Repeat(" ", len(gutter)), " "
		}
	}
	plain = pad(gutter+mark+text, w)
	styled = ansi.Truncate(style.Dim(gutter)+markStyle.Render(mark)+code, w, "")
	if fill := w - ansi.StringWidth(styled); fill > 0 {
		sp := lipgloss.NewStyle()
		if bg != nil {
			sp = sp.Background(bg)
		}
		styled += sp.Render(strings.Repeat(" ", fill))
	}
	return plain, styled
}

// highlighted returns the syntax-highlighted text of a line (tabs already
// expanded), cached per line.
func (m Model) highlighted(fi, hi, li int, text string) string {
	key := [3]int{fi, hi, li}
	code, ok := m.hlCache[key]
	if !ok {
		f := m.files[fi]
		if first, ok := firstLine(f); ok {
			m.hl.Detect(f.Path(), first) // scripts named without an extension
		}
		code = m.hl.Line(f.Path(), text, m.lineBG(f.Hunks[hi].Lines[li].Kind))
		m.hlCache[key] = code
	}
	return code
}

// firstLine is the text of the file's line 1 (the new version's, else the
// old one's), if the diff shows it.
func firstLine(f diff.File) (string, bool) {
	if len(f.Hunks) == 0 {
		return "", false
	}
	for _, l := range f.Hunks[0].Lines {
		if l.Kind != diff.Del && l.New == 1 {
			return l.Text, true
		}
	}
	for _, l := range f.Hunks[0].Lines {
		if l.Kind != diff.Add && l.Old == 1 {
			return l.Text, true
		}
	}
	return "", false
}
