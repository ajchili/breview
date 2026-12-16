package diffview

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Search covers file paths, diff lines and comments. `/` opens a prompt in the footer; enter jumps to the next match.
// While a search is active, n/N step through matches (as in vim) and esc
// clears it, giving n/N back to comment threads (]c/[c always jump
// threads). Matching is smart-case: case-insensitive unless the query has
// an uppercase letter. Matches inside collapsed files expand them.

// smartMatcher returns a predicate for q.
func smartMatcher(q string) func(string) bool {
	if strings.IndexFunc(q, unicode.IsUpper) >= 0 {
		return func(s string) bool { return strings.Contains(s, q) }
	}
	q = strings.ToLower(q)
	return func(s string) bool { return strings.Contains(strings.ToLower(s), q) }
}

// rowText is the searchable text of a row.
func (m Model) rowText(r row) string {
	if r.seg > 0 {
		return "" // continuation of a wrapped line: matched on its first row
	}
	switch r.kind {
	case rowFile:
		f := m.files[r.file]
		return f.OldPath + " " + f.NewPath
	case rowLine:
		return r.line.Text
	case rowPair:
		var parts []string
		for _, li := range rowLines(r) {
			parts = append(parts, m.files[r.file].Hunks[r.hunk].Lines[li].Text)
		}
		return strings.Join(parts, "\n")
	case rowThread:
		return ansi.Strip(r.text)
	}
	return "" // hunk headers and notes aren't searched
}

// fileHasMatch reports whether a file's diff lines contain a match.
func (m Model) fileHasMatch(fi int, match func(string) bool) bool {
	for _, h := range m.files[fi].Hunks {
		for _, l := range h.Lines {
			if match(l.Text) {
				return true
			}
		}
	}
	return false
}

// countMatches counts matching file paths, diff lines (collapsed files
// included) and displayed comment lines.
func (m Model) countMatches(match func(string) bool) int {
	n := 0
	for _, f := range m.files {
		if match(f.OldPath + " " + f.NewPath) {
			n++
		}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if match(l.Text) {
					n++
				}
			}
		}
	}
	for _, r := range m.rows {
		if r.kind == rowThread && match(ansi.Strip(r.text)) {
			n++
		}
	}
	return n
}

// lastRowOf returns the index of a file's last row.
func (m Model) lastRowOf(fi int) int {
	last := -1
	for i, r := range m.rows {
		if r.file == fi {
			last = i
		}
	}
	return last
}

// searchNext moves to the next (dir 1) or previous (dir -1) match,
// wrapping around the ends.
func (m *Model) searchNext(dir int) {
	if m.query == "" || len(m.rows) == 0 {
		return
	}
	match := smartMatcher(m.query)
	wrapped := false
	i := m.cursor
	// Each row is visited at most twice (once per wrap), plus one restart
	// per expanded file.
	for steps := 0; steps < 2*len(m.rows)+len(m.files)+2; steps++ {
		i += dir
		if i < 0 || i >= len(m.rows) {
			if wrapped {
				break
			}
			wrapped = true
			if dir > 0 {
				i = -1
			} else {
				i = len(m.rows)
			}
			continue
		}
		r := m.rows[i]
		if match(m.rowText(r)) {
			m.cursor = i
			m.clamp()
			m.status = m.searchStatus(wrapped)
			return
		}
		if r.kind == rowFile && m.collapsed[r.file] && m.fileHasMatch(r.file, match) {
			m.collapsed[r.file] = false
			cur := m.rows[m.cursor]
			m.rebuild()
			for j, rr := range m.rows {
				if sameSpot(cur, rr) {
					m.cursor = j
					break
				}
			}
			// Resume just inside the newly expanded file.
			i = m.headerRow(r.file)
			if dir < 0 {
				i = m.lastRowOf(r.file) + 1
			}
		}
	}
	m.status = "Pattern not found: " + m.query
}

func (m Model) searchStatus(wrapped bool) string {
	n := m.countMatches(smartMatcher(m.query))
	plural := "es"
	if n == 1 {
		plural = ""
	}
	s := fmt.Sprintf("/%s · %d match%s · n/N next/prev · esc clear", m.query, n, plural)
	if wrapped {
		s = "search wrapped · " + s
	}
	return s
}

// handleSearchInput edits the search prompt.
func (m Model) handleSearchInput(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.prompting = false
		m.input = ""
		m.status = ""
	case "enter":
		m.prompting = false
		if m.input == "" {
			// Like vim: an empty search repeats the last one.
			m.searchNext(1)
			return m, nil
		}
		m.query, m.input = m.input, ""
		m.searchNext(1)
	case "backspace":
		if m.input == "" {
			m.prompting = false
			m.status = ""
			return m, nil
		}
		r := []rune(m.input)
		m.input = string(r[:len(r)-1])
	case "ctrl+u":
		m.input = ""
	default:
		if msg.Text != "" {
			m.input += msg.Text
		}
	}
	return m, nil
}

// clearSearch ends the active search.
func (m *Model) clearSearch() {
	m.query = ""
	m.status = ""
}
