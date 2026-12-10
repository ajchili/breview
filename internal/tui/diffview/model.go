// Package diffview is the TUI view showing a change's files and diffs.
//
// Files matching the collapse patterns (tests, Markdown, lockfiles by
// default) start collapsed in a group at the end. They are never hidden:
// enter/za expands one, zA expands them all.
package diffview

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// BackMsg asks the parent to return to the detail view.
type BackMsg struct{}

// Options configures the view.
type Options struct {
	Summary  forge.ChangeSummary
	Provider forge.Provider
	// Collapse holds the gitignore-style patterns of files to collapse.
	Collapse []string
	OpenURL  func(string) error
	Width    int
	Height   int
}

type rowKind int

const (
	rowFile rowKind = iota
	rowHunk
	rowLine
	rowNote
)

type row struct {
	kind rowKind
	file int // index into Model.files
	hunk int
	line diff.Line
	text string // hunk header or note text
}

// Model is the diff view.
type Model struct {
	opts Options
	seq  uint64

	files     []diff.File
	order     []int  // display order: regular files, then the collapse group
	inGroup   []bool // file matched a collapse pattern
	collapsed []bool // file is currently collapsed
	rows      []row

	cursor, offset int
	width, height  int
	showTree       bool
	pending        string // first key of a two-key binding (]f, za, gg…)
	loading        bool
	err            error
	status         string
}

var nextSeq atomic.Uint64

type loadedMsg struct {
	seq   uint64
	files []diff.File
	err   error
}

type openedMsg struct{ err error }

// New creates the view. Call Init to start loading.
func New(opts Options) Model {
	return Model{
		opts:     opts,
		seq:      nextSeq.Add(1),
		width:    max(opts.Width, 20),
		height:   max(opts.Height, 5),
		showTree: true,
		loading:  true,
	}
}

// Init starts loading the diff.
func (m Model) Init() tea.Cmd {
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		files, err := p.GetDiff(context.Background(), ref)
		return loadedMsg{seq, files, err}
	}
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clamp()
	case loadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		m.err = msg.err
		m.setFiles(msg.files)
	case openedMsg:
		if msg.err != nil {
			m.status = msg.err.Error()
		}
	case tea.KeyPressMsg:
		return m.handleKey(msg.String())
	}
	return m, nil
}

func (m *Model) setFiles(files []diff.File) {
	m.files = files
	m.inGroup = make([]bool, len(files))
	m.collapsed = make([]bool, len(files))
	var regular, group []int
	for i, f := range files {
		if config.Collapsed(m.opts.Collapse, f.Path()) {
			m.inGroup[i], m.collapsed[i] = true, true
			group = append(group, i)
		} else {
			regular = append(regular, i)
		}
	}
	m.order = append(regular, group...) //nolint:gocritic // regular is local; reusing it is intended
	m.cursor, m.offset = 0, 0
	m.rebuild()
}

func (m *Model) rebuild() {
	m.rows = m.rows[:0]
	for _, fi := range m.order {
		f := m.files[fi]
		m.rows = append(m.rows, row{kind: rowFile, file: fi})
		if m.collapsed[fi] {
			continue
		}
		note := func(s string) { m.rows = append(m.rows, row{kind: rowNote, file: fi, text: s}) }
		switch {
		case f.Binary:
			note("Binary file not shown")
		case f.Unavailable:
			note("Diff not provided by the forge (file too large) · o to open in browser")
		case len(f.Hunks) == 0 && f.Status == diff.Renamed:
			note("File renamed without changes")
		case len(f.Hunks) == 0:
			note("No changes to show")
		}
		for hi, h := range f.Hunks {
			m.rows = append(m.rows, row{kind: rowHunk, file: fi, hunk: hi,
				text: fmt.Sprintf("@@ -%d,%d +%d,%d @@ %s", h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Section)})
			for _, l := range h.Lines {
				m.rows = append(m.rows, row{kind: rowLine, file: fi, hunk: hi, line: l})
			}
		}
	}
	m.clamp()
}

func (m Model) handleKey(k string) (Model, tea.Cmd) {
	if m.pending != "" {
		seq := m.pending + k
		m.pending = ""
		switch seq {
		case "]f":
			m.jumpFile(1)
		case "[f":
			m.jumpFile(-1)
		case "]h":
			m.jumpRow(1, rowHunk)
		case "[h":
			m.jumpRow(-1, rowHunk)
		case "za":
			m.toggleCurrent()
		case "zA":
			m.toggleGroup()
		case "gg":
			m.cursor = 0
			m.clamp()
		case "gc":
			m.jumpToGroup()
		}
		return m, nil
	}
	switch k {
	case "]", "[", "z", "g":
		m.pending = k
	case "q", "esc", "backspace":
		return m, func() tea.Msg { return BackMsg{} }
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "ctrl+d", "pgdown", "space":
		m.move(m.bodyRows() / 2)
	case "ctrl+u", "pgup":
		m.move(-m.bodyRows() / 2)
	case "G", "end":
		m.move(len(m.rows))
	case "home":
		m.move(-len(m.rows))
	case "enter":
		m.toggleCurrent()
	case "t":
		m.showTree = !m.showTree
	case "o":
		if m.opts.OpenURL != nil {
			open, u := m.opts.OpenURL, m.opts.Summary.URL
			return m, func() tea.Msg { return openedMsg{open(u)} }
		}
	}
	return m, nil
}

func (m *Model) move(d int) {
	m.cursor += d
	m.clamp()
}

func (m *Model) clamp() {
	m.cursor = max(0, min(m.cursor, len(m.rows)-1))
	rows := m.bodyRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	m.offset = max(0, min(m.offset, len(m.rows)-rows))
}

// currentFile is the file index under the cursor, or -1.
func (m Model) currentFile() int {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return -1
	}
	return m.rows[m.cursor].file
}

// jumpFile moves to the next/previous file header, skipping collapsed files.
func (m *Model) jumpFile(dir int) {
	for i := m.cursor + dir; i >= 0 && i < len(m.rows); i += dir {
		r := m.rows[i]
		if r.kind == rowFile && !m.collapsed[r.file] && (dir > 0 || r.file != m.currentFile()) {
			m.cursor = i
			m.clamp()
			return
		}
	}
	if dir < 0 { // already inside the first file: go to its header
		if h := m.headerRow(m.currentFile()); h >= 0 {
			m.cursor = h
			m.clamp()
		}
	}
}

func (m *Model) jumpRow(dir int, kind rowKind) {
	for i := m.cursor + dir; i >= 0 && i < len(m.rows); i += dir {
		if m.rows[i].kind == kind {
			m.cursor = i
			m.clamp()
			return
		}
	}
}

func (m *Model) headerRow(file int) int {
	for i, r := range m.rows {
		if r.kind == rowFile && r.file == file {
			return i
		}
	}
	return -1
}

func (m *Model) toggleCurrent() {
	f := m.currentFile()
	if f < 0 {
		return
	}
	m.collapsed[f] = !m.collapsed[f]
	m.rebuild()
	m.cursor = m.headerRow(f)
	m.clamp()
}

// toggleGroup expands every collapse-group file if any is collapsed,
// otherwise collapses them all.
func (m *Model) toggleGroup() {
	anyCollapsed := false
	for i := range m.files {
		if m.inGroup[i] && m.collapsed[i] {
			anyCollapsed = true
		}
	}
	keep := m.currentFile()
	for i := range m.files {
		if m.inGroup[i] {
			m.collapsed[i] = !anyCollapsed
		}
	}
	m.rebuild()
	if keep >= 0 {
		m.cursor = m.headerRow(keep)
	}
	m.clamp()
}

func (m *Model) jumpToGroup() {
	for i, r := range m.rows {
		if r.kind == rowFile && m.inGroup[r.file] {
			m.cursor = i
			m.clamp()
			return
		}
	}
}

const headerRows, footerRows = 2, 1

func (m Model) bodyRows() int { return max(1, m.height-headerRows-footerRows) }

func (m Model) groupCount() (total, collapsed int) {
	for i := range m.files {
		if m.inGroup[i] {
			total++
			if m.collapsed[i] {
				collapsed++
			}
		}
	}
	return total, collapsed
}

var (
	boldStyle  = lipgloss.NewStyle().Bold(true)
	dimStyle   = lipgloss.NewStyle().Faint(true)
	refStyle   = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	addStyle   = lipgloss.NewStyle().Foreground(lipgloss.Green)
	delStyle   = lipgloss.NewStyle().Foreground(lipgloss.Red)
	hunkStyle  = lipgloss.NewStyle().Foreground(lipgloss.Cyan).Faint(true)
	fileStyle  = lipgloss.NewStyle().Bold(true)
	cursorSty  = lipgloss.NewStyle().Reverse(true)
	treeSelSty = lipgloss.NewStyle().Reverse(true)
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

// View renders the diff view.
func (m Model) View() string {
	var b strings.Builder
	total, collapsed := m.groupCount()
	head := refStyle.Render(m.opts.Summary.Ref.String()) + " " + boldStyle.Render(m.opts.Summary.Title)
	info := dimStyle.Render(fmt.Sprintf("%d files", len(m.files)))
	if total > 0 {
		info += dimStyle.Render(fmt.Sprintf(" · %d collapsed", collapsed))
	}
	avail := max(10, m.width-lipgloss.Width(info)-1)
	if lipgloss.Width(head) > avail {
		head = ansi.Truncate(head, avail, "…")
	}
	b.WriteString(head + strings.Repeat(" ", max(1, m.width-lipgloss.Width(head)-lipgloss.Width(info))) + info + "\n\n")

	rows := m.bodyRows()
	var body []string
	switch {
	case m.loading:
		body = []string{dimStyle.Render("Loading diff…")}
	case m.err != nil:
		body = []string{errStyle.Render("Could not load diff: " + m.err.Error()), "", dimStyle.Render("q to go back · o to open in browser")}
	case len(m.files) == 0:
		body = []string{dimStyle.Render("No file changes.")}
	default:
		body = m.renderPanes(rows)
	}
	for i := range rows {
		if i < len(body) {
			b.WriteString(body[i])
		}
		b.WriteString("\n")
	}

	footer := "q back · j/k move · ]f/[f file · ]h/[h hunk · enter/za collapse · zA all · gc collapsed · t tree · o browser"
	if m.status != "" {
		footer = m.status
	}
	b.WriteString(dimStyle.Render(ansi.Truncate(footer, m.width, "…")))
	return b.String()
}

func (m Model) treeWidth() int {
	if !m.showTree || m.width < 90 {
		return 0
	}
	return min(40, m.width/3)
}

func (m Model) renderPanes(rows int) []string {
	tw := m.treeWidth()
	dw := m.width
	if tw > 0 {
		dw = m.width - tw - 1
	}
	diffLines := make([]string, 0, rows)
	end := min(len(m.rows), m.offset+rows)
	for i := m.offset; i < end; i++ {
		diffLines = append(diffLines, m.renderRow(m.rows[i], dw, i == m.cursor))
	}
	if tw == 0 {
		return diffLines
	}
	tree := m.renderTree(tw, rows)
	out := make([]string, rows)
	sep := dimStyle.Render("│")
	for i := range rows {
		var l, r string
		if i < len(tree) {
			l = tree[i]
		}
		if i < len(diffLines) {
			r = diffLines[i]
		}
		out[i] = pad(l, tw) + sep + r
	}
	return out
}

func statusLetter(s diff.Status) string {
	switch s {
	case diff.Added:
		return addStyle.Render("A")
	case diff.Deleted:
		return delStyle.Render("D")
	case diff.Renamed:
		return refStyle.Render("R")
	}
	return dimStyle.Render("M")
}

func (m Model) renderTree(w, rows int) []string {
	cur := m.currentFile()
	type entry struct {
		text string
		file int
	}
	var entries []entry
	total, _ := m.groupCount()
	for n, fi := range m.order {
		if total > 0 && n == len(m.order)-total {
			entries = append(entries, entry{dimStyle.Render(fmt.Sprintf("Collapsed (%d)", total)), -1})
		}
		f := m.files[fi]
		name := leftTruncate(f.Path(), w-4)
		text := " " + statusLetter(f.Status) + " " + name
		if m.collapsed[fi] {
			text = " " + statusLetter(f.Status) + " " + dimStyle.Render(name)
		}
		if fi == cur {
			text = treeSelSty.Render(pad(" "+string(statusRune(f.Status))+" "+name, w))
		}
		entries = append(entries, entry{text, fi})
	}
	// Scroll so the current file stays visible.
	sel := 0
	for i, e := range entries {
		if e.file == cur {
			sel = i
		}
	}
	start := max(0, min(sel-rows/2, len(entries)-rows))
	var out []string
	for i := start; i < len(entries) && len(out) < rows; i++ {
		out = append(out, entries[i].text)
	}
	return out
}

func statusRune(s diff.Status) rune {
	switch s {
	case diff.Added:
		return 'A'
	case diff.Deleted:
		return 'D'
	case diff.Renamed:
		return 'R'
	}
	return 'M'
}

func (m Model) renderRow(r row, w int, selected bool) string {
	f := m.files[r.file]
	var plain, styled string
	switch r.kind {
	case rowFile:
		arrow := "▾"
		if m.collapsed[r.file] {
			arrow = "▸"
		}
		name := f.Path()
		if f.Status == diff.Renamed && f.OldPath != f.NewPath {
			name = f.OldPath + " → " + f.NewPath
		}
		counts := fmt.Sprintf("+%d −%d", f.Additions, f.Deletions)
		tag := ""
		if m.collapsed[r.file] {
			tag = "  [collapsed]"
		}
		plain = fmt.Sprintf("%s %s  %s%s", arrow, name, counts, tag)
		if m.collapsed[r.file] {
			styled = dimStyle.Render(plain)
		} else {
			styled = fileStyle.Render(arrow+" "+name) + "  " + addStyle.Render(fmt.Sprintf("+%d", f.Additions)) + " " + delStyle.Render(fmt.Sprintf("−%d", f.Deletions))
		}
	case rowHunk:
		plain = r.text
		styled = hunkStyle.Render(ansi.Truncate(plain, w, "…"))
	case rowNote:
		plain = "  " + r.text
		styled = dimStyle.Render(plain)
	case rowLine:
		l := r.line
		oldN, newN, mark := "", "", " "
		if l.Old > 0 {
			oldN = fmt.Sprint(l.Old)
		}
		if l.New > 0 {
			newN = fmt.Sprint(l.New)
		}
		switch l.Kind {
		case diff.Add:
			mark = "+"
		case diff.Del:
			mark = "-"
		}
		text := strings.ReplaceAll(l.Text, "\t", "    ")
		gutter := fmt.Sprintf("%4s %4s ", oldN, newN)
		plain = gutter + mark + text
		body := ansi.Truncate(mark+text, max(1, w-len(gutter)), "…")
		switch l.Kind {
		case diff.Add:
			body = addStyle.Render(body)
		case diff.Del:
			body = delStyle.Render(body)
		}
		styled = dimStyle.Render(gutter) + body
	}
	if selected {
		return cursorSty.Render(pad(ansi.Truncate(plain, w, "…"), w))
	}
	return ansi.Truncate(styled, w, "…")
}

// pad pads s with spaces to exactly w cells (truncating if longer).
func pad(s string, w int) string {
	s = ansi.Truncate(s, w, "")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// leftTruncate keeps the end of a path, which is the most informative part.
func leftTruncate(s string, w int) string {
	if w <= 1 || ansi.StringWidth(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && ansi.StringWidth(string(r)) > w-1 {
		r = r[1:]
	}
	return "…" + string(r)
}
