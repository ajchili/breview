package diffview

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
)

// Vim-style counted moves: a count before j/k (20j, 5k), or the same
// typed at the : prompt (:20j, :5k), where a bare number (:42) goes to
// that line of the current file.

// maxCount keeps a mistyped count from overflowing.
const maxCount = 99999

// addCount appends a digit to the pending count.
func (m *Model) addCount(d string) {
	n, _ := strconv.Atoi(strconv.Itoa(m.count) + d)
	m.count = min(n, maxCount)
}

// takeCount returns and clears the pending count (1 when there is none).
func (m *Model) takeCount() int {
	n := max(1, m.count)
	m.count = 0
	return n
}

// moveLines moves n displayed lines (rows the cursor can rest on), so
// wrapped lines and spacing count once.
func (m *Model) moveLines(n int) {
	step := 1
	if n < 0 {
		step, n = -1, -n
	}
	for range n {
		prev := m.cursor
		m.move(step)
		if m.cursor == prev {
			break
		}
	}
}

var commandRe = regexp.MustCompile(`^(\d+)\s*([jk]?)$`)

// runCommand executes the : prompt's input.
func (m *Model) runCommand(cmd string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	sub := commandRe.FindStringSubmatch(cmd)
	if sub == nil {
		m.status = fmt.Sprintf("Unknown command :%s (try :20j, :5k or :42)", cmd)
		return
	}
	n, err := strconv.Atoi(sub[1])
	if err != nil {
		n = maxCount
	}
	switch sub[2] {
	case "j":
		m.moveLines(n)
	case "k":
		m.moveLines(-n)
	default:
		m.gotoLine(n)
	}
}

// gotoLine moves to line n of the current file: its new version, or the
// old one for a deleted line. Lines outside the diff go to the nearest
// shown line after it (else before it).
func (m *Model) gotoLine(n int) {
	fi := m.currentFile()
	if fi < 0 {
		return
	}
	if m.collapsed[fi] {
		m.collapsed[fi] = false
		m.rebuild()
	}
	best, bestLine := -1, 0
	for i, r := range m.rows {
		if r.file != fi || r.seg > 0 {
			continue
		}
		l, ok := m.rowLineNumber(r)
		if !ok {
			continue
		}
		if l == n {
			best = i
			break
		}
		// Prefer the first line after n, else the last one before it.
		if best < 0 || (l > n && (bestLine < n || l < bestLine)) || (l < n && bestLine < n && l > bestLine) {
			best, bestLine = i, l
		}
	}
	if best < 0 {
		m.status = fmt.Sprintf("No lines of %s are in the diff", m.files[fi].Path())
		return
	}
	m.cursor = best
	m.clamp()
	if l, _ := m.rowLineNumber(m.rows[best]); l != n {
		m.status = fmt.Sprintf("Line %d isn't in the diff; went to line %d", n, l)
	}
}

// rowLineNumber is the file line a code row shows: the new version's
// number, or the old one's for a deleted line.
func (m Model) rowLineNumber(r row) (int, bool) {
	var l diff.Line
	switch r.kind {
	case rowLine:
		l = r.line
	case rowPair:
		lines := m.files[r.file].Hunks[r.hunk].Lines
		switch {
		case r.li2 >= 0:
			l = lines[r.li2]
		case r.li >= 0:
			l = lines[r.li]
		default:
			return 0, false
		}
	default:
		return 0, false
	}
	if l.Kind == diff.Del {
		return l.Old, true
	}
	return l.New, true
}

// handleCommandInput edits the : prompt.
func (m Model) handleCommandInput(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.commanding, m.input = false, ""
	case "enter":
		m.commanding = false
		cmd := m.input
		m.input = ""
		m.status = ""
		m.runCommand(cmd)
	case "backspace":
		if m.input == "" {
			m.commanding = false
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
