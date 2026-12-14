package diffview

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/tui/style"
)

// Line ranges, suggestions and composer extras.
//
// `v` starts a selection at the cursor; moving extends it. `c` comments on
// the selected lines and `C` drafts a suggested change for them (`C`
// without a selection suggests on the current line). A range must stay in
// one hunk. In the composer, ctrl+e opens $VISUAL/$EDITOR and ctrl+p
// toggles a rendered markdown preview.

// lineRow reports whether a row shows diff lines.
func lineRow(r row) bool { return r.kind == rowLine || r.kind == rowPair }

// visualIndex is the row index of the selection's start, or -1.
func (m Model) visualIndex() int {
	if !m.visual {
		return -1
	}
	for i, r := range m.rows {
		if sameSpot(m.visualAnchor, r) {
			return i
		}
	}
	return -1
}

// inSelection reports whether row i is part of the visual selection.
func (m Model) inSelection(i int) bool {
	a := m.visualIndex()
	if a < 0 || !lineRow(m.rows[i]) {
		return false
	}
	lo, hi := min(a, m.cursor), m.lineEnd(max(a, m.cursor))
	return i >= lo && i <= hi
}

func (m *Model) startVisual() {
	if m.cursor >= len(m.rows) || !lineRow(m.rows[m.cursor]) {
		m.status = "Move to a diff line to start a selection"
		return
	}
	m.visual, m.visualAnchor = true, m.rows[m.cursor]
	m.status = ""
}

// selectedRows returns the line rows of the selection (or just the
// cursor's row), checking they share a file and hunk.
func (m Model) selectedRows() ([]row, error) {
	if m.cursor >= len(m.rows) {
		return nil, fmt.Errorf("move to a diff line to comment")
	}
	a := m.visualIndex()
	if a < 0 {
		if !lineRow(m.rows[m.cursor]) {
			return nil, fmt.Errorf("move to a diff line to comment")
		}
		return []row{m.rows[m.cursor]}, nil
	}
	lo, hi := min(a, m.cursor), max(a, m.cursor)
	var out []row
	for i := lo; i <= hi; i++ {
		r := m.rows[i]
		if r.kind == rowFile || r.kind == rowHunk {
			return nil, fmt.Errorf("a range must stay within one hunk")
		}
		if lineRow(r) && r.seg == 0 { // a wrapped line once, not per row
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("select some diff lines")
	}
	return out, nil
}

// rangePosition anchors a comment on rows: the last line, with the first
// as the range start when they differ.
func (m Model) rangePosition(rows []row) *forge.Position {
	end, _ := m.linePosition(rows[len(rows)-1])
	if len(rows) == 1 {
		return end
	}
	start, _ := m.linePosition(rows[0])
	if start.Side == end.Side && start.Line == end.Line {
		return end
	}
	end.StartLine, end.StartSide = start.Line, start.Side
	return end
}

// newSideText collects the new version of the selected lines, which a
// suggestion replaces.
func (m Model) newSideText(rows []row) []string {
	var out []string
	for _, r := range rows {
		var l diff.Line
		switch r.kind {
		case rowLine:
			l = r.line
		case rowPair:
			if r.li2 < 0 {
				continue
			}
			l = m.files[r.file].Hunks[r.hunk].Lines[r.li2]
		}
		if l.Kind != diff.Del {
			out = append(out, l.Text)
		}
	}
	return out
}

// agentFocus describes the selection, line or file under the cursor for
// the agent.
func (m Model) agentFocus() string {
	if rows, err := m.selectedRows(); err == nil {
		pos := m.rangePosition(rows)
		side := "new version"
		if pos.Side == forge.SideOld {
			side = "old version (before the change)"
		}
		if pos.IsRange() {
			return fmt.Sprintf("%s, lines %d–%d of the %s", pos.Path, pos.StartLine, pos.Line, side)
		}
		return fmt.Sprintf("%s, line %d of the %s", pos.Path, pos.Line, side)
	}
	if f := m.currentFile(); f >= 0 && f < len(m.files) {
		return m.files[f].Path()
	}
	return ""
}

func describe(pos *forge.Position) string {
	if pos.IsRange() {
		return fmt.Sprintf("%s:%d–%d (%s)", pos.Path, pos.StartLine, pos.Line, pos.Side)
	}
	return fmt.Sprintf("%s:%d (%s)", pos.Path, pos.Line, pos.Side)
}

// startLineComment opens the composer on the selection or current line;
// suggest prefills a suggestion block.
func (m *Model) startLineComment(suggest bool) tea.Cmd {
	rows, err := m.selectedRows()
	if err != nil {
		m.status = strings.ToUpper(err.Error()[:1]) + err.Error()[1:]
		return nil
	}
	pos := m.rangePosition(rows)
	title, body := "Comment on "+describe(pos), ""
	if suggest {
		if pos.Side != forge.SideNew {
			m.status = "Suggestions replace lines of the new version: select added or unchanged lines"
			return nil
		}
		title = "Suggest a change to " + describe(pos)
		body = "```suggestion\n" + strings.Join(m.newSideText(rows), "\n") + "\n```\n"
	}
	m.visual = false
	m.composer = newComposer(title, body, m.width)
	m.composer.kind, m.composer.pos = forge.DraftInline, pos
	m.composer.orig = "" // a prefilled suggestion still counts as unsaved work
	m.clamp()
	return m.composer.ta.Focus()
}

// Editor support.

type editorDoneMsg struct {
	text string
	err  error
}

func editorCommand() []string {
	for _, v := range []string{"VISUAL", "EDITOR"} {
		if f := strings.Fields(os.Getenv(v)); len(f) > 0 {
			return f
		}
	}
	return []string{"vi"}
}

// openEditor suspends the TUI and edits the composer text in $EDITOR.
func (m *Model) openEditor() tea.Cmd {
	f, err := os.CreateTemp("", "breview-*.md")
	if err != nil {
		m.status = "Could not open editor: " + err.Error()
		return nil
	}
	path := f.Name()
	_, werr := f.WriteString(m.composer.ta.Value())
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(path)
		m.status = "Could not open editor: could not write temp file"
		return nil
	}
	args := editorCommand()
	cmd := exec.Command(args[0], append(args[1:], path)...) //nolint:gosec // the user's own $EDITOR
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorDoneMsg{err: err}
		}
		data, rerr := os.ReadFile(path)
		return editorDoneMsg{text: strings.TrimRight(string(data), "\n"), err: rerr}
	})
}

func (m *Model) applyEditor(msg editorDoneMsg) {
	if m.composer == nil {
		return
	}
	if msg.err != nil {
		m.status = "Editor failed: " + msg.err.Error()
		return
	}
	m.composer.ta.SetValue(msg.text)
	m.composer.preview = ""
	m.status = ""
}

// Markdown preview.

func (m *Model) togglePreview() {
	c := m.composer
	if c.preview != "" {
		c.preview = ""
		return
	}
	glamourStyle := "light"
	if m.opts.Dark {
		glamourStyle = "dark"
	}
	text := strings.TrimSpace(c.ta.Value())
	if text == "" {
		c.preview = style.Dim("(nothing to preview)")
		return
	}
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(glamourStyle), glamour.WithWordWrap(max(20, m.width-4)))
	if err == nil {
		if out, err := r.Render(text); err == nil {
			c.preview = strings.Trim(out, "\n")
			return
		}
	}
	c.preview = text
}
