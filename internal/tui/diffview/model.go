// Package diffview is the TUI view showing a change's files and diffs.
//
// Files matching the collapse patterns (tests, Markdown, lockfiles by
// default) start collapsed in a group at the end. They are never hidden:
// enter/za expands one, zA expands them all.
package diffview

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/highlight"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui/style"
)

// BackMsg asks the parent to return to the detail view.
type BackMsg struct{}

// Options configures the view.
type Options struct {
	Summary forge.ChangeSummary
	// Change is the loaded change (head SHA etc.). Optional.
	Change   *forge.Change
	Provider forge.Provider
	// Collapse holds the gitignore-style patterns of files to collapse.
	Collapse []string
	OpenURL  func(string) error
	Width    int
	Height   int
	// Dark selects the syntax-highlighting and diff background palette.
	Dark bool
	// Syntax names a Chroma style; empty means GitHub's light/dark.
	Syntax string
	// Profile is the terminal's color support; the zero value (Unknown)
	// is treated as true color.
	Profile colorprofile.Profile
	// Now returns the current time (for comment ages). Optional.
	Now func() time.Time
	// Split starts in the side-by-side layout.
	Split bool
	// Wrap starts with long lines wrapped rather than cut off.
	Wrap bool
	// Viewed stores files marked viewed. Optional; nil keeps marks in
	// memory only.
	Viewed *state.Viewed
	// Local computes diffs with git when the API can't. Optional.
	Local LocalDiffer
	// Drafts stores pending review comments. Optional; nil disables
	// commenting.
	Drafts *state.Drafts
	// Answers stores the agent's inline answers. Optional.
	Answers *state.Answers
}

type rowKind int

const (
	rowFile rowKind = iota
	rowHunk
	rowLine
	rowPair // side-by-side: li on the left (old), li2 on the right (new); -1 = blank
	rowNote
	rowThread
	rowDraft  // one display line of a pending draft comment
	rowAnswer // one display line of an agent's inline answer
	rowBlank  // spacing around an expanded file; the cursor skips it
)

type row struct {
	kind   rowKind
	file   int // index into Model.files
	hunk   int
	li     int // line index within the hunk
	li2    int // rowPair: right-hand line index
	line   diff.Line
	text   string // hunk header, note, or one display line of a thread
	thread int    // index into Model.threads for rowThread
	draft  int    // index into Model.review.Drafts for rowDraft
	answer int    // index into Model.answers for rowAnswer
	seg    int    // rowLine/rowPair: wrapped continuation row (0 = the line's first row)
}

// Model is the diff view.
type Model struct {
	opts Options
	seq  uint64

	files     []diff.File
	order     []int  // display order: regular files, then the collapse group
	inGroup   []bool // file matched a collapse pattern
	collapsed []bool // file is currently collapsed
	viewed    []bool // file is marked viewed
	rows      []row

	remoteViewed map[string]bool // the forge's viewed state, once loaded

	review    state.Pending  // local draft review
	answers   []state.Answer // the agent's inline answers
	convos    []state.Thread // answers grouped into conversations
	draftsErr error          // drafts couldn't be read: commenting disabled
	composer  *composer      // open comment editor, if any
	submit    *submitDialog  // open submit dialog, if any

	help         bool // showing all keys (?)
	visual       bool // selecting a line range (v)
	visualAnchor row  // where the selection started

	threads     []forge.Thread
	threadsErr  error
	fileThreads map[int][]int // file index → thread indices
	expanded    map[int]bool  // thread index → shown in full (resolved threads start folded)

	hl      *highlight.Highlighter
	hlCache map[[3]int]string  // (file, hunk, line) → highlighted text
	mdCache map[mdKey][]string // rendered markdown (answers, comments)

	cursor, offset int
	width, height  int
	showTree       bool
	split          bool   // side-by-side layout chosen (see splitActive)
	wrap           bool   // long lines wrap onto continuation rows
	prompting      bool   // typing a search in the footer
	commanding     bool   // typing a : command in the footer
	count          int    // vim-style count typed before a motion (20j)
	input          string // search prompt text
	query          string // active search; n/N step through its matches
	pending        string // first key of a two-key binding (]f, za, gg…)
	loading        bool
	localLoading   bool              // git fallback running
	localErr       error             // git fallback failed (shown on unavailable files)
	full           map[int]diff.File // file → its normal diff, while shown in full (E)
	fullLoading    map[int]bool
	err            error
	status         string
}

var nextSeq atomic.Uint64

type loadedMsg struct {
	seq   uint64
	files []diff.File
	err   error
}

type threadsMsg struct {
	seq     uint64
	threads []forge.Thread
	err     error
}

type openedMsg struct{ err error }

// New creates the view. Call Init to start loading.
func New(opts Options) Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := Model{
		opts:     opts,
		hl:       highlight.NewStyle(opts.Syntax, opts.Dark),
		hlCache:  map[[3]int]string{},
		mdCache:  map[mdKey][]string{},
		expanded: map[int]bool{},
		seq:      nextSeq.Add(1),
		width:    max(opts.Width, 20),
		height:   max(opts.Height, 5),
		showTree: true,
		split:    opts.Split,
		wrap:     opts.Wrap,
		loading:  true,
	}
	m.loadDrafts()
	m.loadAnswers()
	return m
}

// Init starts loading the diff and its comment threads.
func (m Model) Init() tea.Cmd {
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	return tea.Batch(
		func() tea.Msg {
			files, err := p.GetDiff(context.Background(), ref)
			return loadedMsg{seq, files, err}
		},
		func() tea.Msg {
			ts, err := p.ListThreads(context.Background(), ref)
			return threadsMsg{seq, ts, err}
		},
		m.loadRemoteViewed(),
	)
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if _, isKey := msg.(tea.KeyPressMsg); !isKey {
		// Cursor blinks and the like for open editors; keys are handled
		// below.
		var cmds []tea.Cmd
		var cmd tea.Cmd
		if m.composer != nil {
			m.composer.ta, cmd = m.composer.ta.Update(msg)
			cmds = append(cmds, cmd)
		}
		if m.submit != nil {
			m.submit.ta, cmd = m.submit.ta.Update(msg)
			cmds = append(cmds, cmd)
		}
		m, cmd = m.update(msg)
		return m, tea.Batch(append(cmds, cmd)...)
	}
	return m.update(msg)
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case agent.AnswersChanged:
		if msg.Ref == m.opts.Summary.Ref {
			m.loadAnswers()
			m.rebuildKeepingCursor()
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.composer != nil {
			m.composer.ta.SetWidth(max(20, m.width-2))
		}
		m.rebuildKeepingCursor() // thread text and wrapped lines follow the width
	case threadsMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.threads, m.threadsErr = msg.threads, msg.err
		for i, t := range m.threads {
			m.expanded[i] = !t.Resolved
		}
		m.indexThreads()
		m.rebuildKeepingCursor()
		if msg.err != nil {
			m.status = "Could not load comments: " + msg.err.Error()
		}
	case loadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		m.err = msg.err
		m.setFiles(msg.files)
		m.applyRemoteViewed()
		if m.needsLocal() {
			return m, m.startLocal()
		}
	case localMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.applyLocal(msg)
	case fullMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.applyFull(msg)
	case remoteViewedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		if msg.err != nil {
			m.status = "Could not load viewed files: " + msg.err.Error()
			return m, nil
		}
		m.remoteViewed = msg.viewed
		m.applyRemoteViewed()
	case viewedSyncedMsg:
		if msg.err != nil {
			m.status = "Could not sync viewed state of " + msg.path + ": " + msg.err.Error()
		}
	case openedMsg:
		if msg.err != nil {
			m.status = msg.err.Error()
		}
	case resolvedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.applyResolved(msg)
	case editorDoneMsg:
		m.applyEditor(msg)
	case submittedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		return m, m.applySubmitted(msg)
	case tea.KeyPressMsg:
		if m.submit != nil {
			return m.handleSubmitKey(msg)
		}
		if m.composer != nil {
			return m.handleComposerKey(msg)
		}
		if m.prompting {
			return m.handleSearchInput(msg)
		}
		if m.commanding {
			return m.handleCommandInput(msg)
		}
		if m.help {
			m.help = false
			return m, nil
		}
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
	m.full, m.fullLoading = nil, nil
	m.loadLocalViewed()
	m.cursor, m.offset = 0, 0
	m.hlCache = map[[3]int]string{}
	m.indexThreads()
	m.rebuild()
	m.skipReviewed()
}

// indexThreads maps threads to files by path (new path, or old path for
// threads on removed lines). Threads on files not in the diff are dropped.
func (m *Model) indexThreads() {
	m.fileThreads = map[int][]int{}
	if len(m.files) == 0 {
		return
	}
	byPath := map[string]int{}
	for i, f := range m.files {
		byPath[f.OldPath] = i
		byPath[f.NewPath] = i
	}
	for ti, t := range m.threads {
		if fi, ok := byPath[t.Path]; ok {
			m.fileThreads[fi] = append(m.fileThreads[fi], ti)
		}
	}
}

// rebuildKeepingCursor rebuilds rows and keeps the cursor on the same file
// (and line, when it still exists).
func (m *Model) rebuildKeepingCursor() {
	if len(m.rows) == 0 {
		m.rebuild()
		return
	}
	prev := m.rows[min(m.cursor, len(m.rows)-1)]
	m.rebuild()
	for i, r := range m.rows {
		if sameSpot(prev, r) {
			m.cursor = i
			break
		}
	}
	m.clamp()
}

type anchor struct {
	side forge.Side
	line int
}

func lineAnchors(l diff.Line) []anchor {
	switch l.Kind {
	case diff.Add:
		return []anchor{{forge.SideNew, l.New}}
	case diff.Del:
		return []anchor{{forge.SideOld, l.Old}}
	}
	return []anchor{{forge.SideNew, l.New}, {forge.SideOld, l.Old}}
}

func (m *Model) rebuild() {
	m.rows = m.rows[:0]
	if orphans := m.orphanDrafts(); len(orphans) > 0 && len(m.order) > 0 {
		// Rows need a file; the first one stands in (nothing file-specific
		// is drawn for these rows).
		fi := m.order[0]
		m.rows = append(m.rows, row{kind: rowNote, file: fi, text: "Pending comments whose line or thread isn't in this diff:"})
		for _, di := range orphans {
			m.appendDraft(fi, di)
		}
	}
	if top := m.topAnswers(); len(top) > 0 && len(m.order) > 0 {
		fi := m.order[0]
		for _, ai := range top {
			m.appendAnswer(fi, ai)
		}
	}
	prevOpen := false
	for _, fi := range m.order {
		f := m.files[fi]
		// A blank row sets expanded files apart from their neighbours;
		// runs of collapsed files stay compact.
		if len(m.rows) > 0 && (prevOpen || !m.collapsed[fi]) {
			m.rows = append(m.rows, row{kind: rowBlank, file: fi})
		}
		prevOpen = !m.collapsed[fi]
		m.rows = append(m.rows, row{kind: rowFile, file: fi})
		if m.collapsed[fi] {
			continue
		}
		// Which of this file's threads land on a visible line?
		atLine := map[anchor][]int{}
		for _, ti := range m.fileThreads[fi] {
			t := m.threads[ti]
			atLine[anchor{t.Side, t.Line}] = append(atLine[anchor{t.Side, t.Line}], ti)
		}
		placed := map[int]bool{}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				for _, a := range lineAnchors(l) {
					for _, ti := range atLine[a] {
						placed[ti] = true
					}
				}
			}
		}
		for _, ti := range m.fileThreads[fi] {
			if !placed[ti] {
				m.appendThread(fi, ti)
			}
		}
		draftsAt, unplacedDrafts := m.draftAnchors(fi)
		for _, di := range unplacedDrafts {
			m.appendDraft(fi, di)
		}
		answersAt, unplacedAnswers := m.answerAnchors(fi)
		for _, ai := range unplacedAnswers {
			m.appendAnswer(fi, ai)
		}
		note := func(s string) { m.rows = append(m.rows, row{kind: rowNote, file: fi, text: s}) }
		switch {
		case f.Binary:
			note("Binary file not shown")
		case f.Unavailable:
			note(m.unavailableNote())
		case len(f.Hunks) == 0 && f.Status == diff.Renamed:
			note("File renamed without changes")
		case len(f.Hunks) == 0:
			note("No changes to show")
		}
		for hi, h := range f.Hunks {
			m.rows = append(m.rows, row{kind: rowHunk, file: fi, hunk: hi,
				text: fmt.Sprintf("@@ -%d,%d +%d,%d @@ %s", h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Section)})
			// Threads follow the row showing their line.
			threadsAfter := func(lis ...int) {
				done, doneDraft := map[int]bool{}, map[int]bool{}
				for _, li := range lis {
					if li < 0 {
						continue
					}
					for _, a := range lineAnchors(h.Lines[li]) {
						for _, ti := range atLine[a] {
							if !done[ti] {
								done[ti] = true
								m.appendThread(fi, ti)
							}
						}
					}
				}
				// Then drafts on the same line(s), below existing discussion.
				for _, li := range lis {
					if li < 0 {
						continue
					}
					for _, a := range lineAnchors(h.Lines[li]) {
						for _, di := range draftsAt[a] {
							if !doneDraft[di] {
								doneDraft[di] = true
								m.appendDraft(fi, di)
							}
						}
					}
				}
				// Then the agent's answers about these lines.
				doneAnswer := map[int]bool{}
				for _, li := range lis {
					if li < 0 {
						continue
					}
					for _, a := range lineAnchors(h.Lines[li]) {
						for _, ai := range answersAt[a] {
							if !doneAnswer[ai] {
								doneAnswer[ai] = true
								m.appendAnswer(fi, ai)
							}
						}
					}
				}
			}
			if m.splitActive() {
				for _, p := range pairLines(h.Lines) {
					m.appendSegments(row{kind: rowPair, file: fi, hunk: hi, li: p[0], li2: p[1]})
					threadsAfter(p[0], p[1])
				}
				continue
			}
			for li, l := range h.Lines {
				m.appendSegments(row{kind: rowLine, file: fi, hunk: hi, li: li, line: l})
				threadsAfter(li)
			}
		}
	}
	m.clamp()
}

const threadIndent = 11 // aligns thread boxes with the code column

// appendThread adds a thread's display rows (one row per wrapped line).
func (m *Model) appendThread(fi, ti int) {
	for _, text := range m.threadLines(ti) {
		m.rows = append(m.rows, row{kind: rowThread, file: fi, thread: ti, text: text})
	}
	for _, di := range m.replyDrafts(m.threads[ti].ID) {
		m.appendDraft(fi, di)
	}
}

func (m Model) threadLines(ti int) []string {
	t := m.threads[ti]
	w := max(20, m.diffWidth()-threadIndent-3)
	now := m.opts.Now()
	head := func(c forge.Comment) string {
		s := "@" + c.Author
		if !c.CreatedAt.IsZero() {
			s += " · " + shortAgo(now.Sub(c.CreatedAt))
		}
		return s
	}
	var tags []string
	if t.Resolved {
		tags = append(tags, "resolved")
	}
	if t.Outdated() {
		tags = append(tags, "outdated")
	}
	first := "💬 " + head(t.Comments[0])
	if len(tags) > 0 {
		first += " · " + strings.Join(tags, " · ")
	}
	if !m.expanded[ti] {
		n := len(t.Comments)
		plural := "s"
		if n == 1 {
			plural = ""
		}
		return []string{fmt.Sprintf("%s · %d comment%s · enter to expand", first, n, plural)}
	}
	out := []string{first}
	for ci, c := range t.Comments {
		indent := ""
		if ci > 0 {
			out = append(out, "↳ "+head(c))
			indent = "  "
		}
		for _, l := range m.markdownLines(c.Body, w-len(indent)) {
			out = append(out, indent+l)
		}
	}
	return out
}

// wrap breaks text into lines of at most w cells, preserving blank lines.
func wrap(text string, w int) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(para) == "" {
			out = append(out, "")
			continue
		}
		line := ""
		for _, word := range strings.Fields(para) {
			switch {
			case line == "":
				line = word
			case ansi.StringWidth(line)+1+ansi.StringWidth(word) <= w:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
			for ansi.StringWidth(line) > w { // hard-break very long words
				out = append(out, ansi.Truncate(line, w, ""))
				line = ansi.TruncateLeft(line, w, "")
			}
		}
		out = append(out, line)
	}
	return out
}

func shortAgo(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", max(0, int(d.Minutes())))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// jumpThread moves to the next/previous thread, expanding a collapsed file
// that has threads on the way, so discussion is never hidden.
func (m *Model) jumpThread(dir int) {
	isThreadStart := func(i int) bool {
		return m.rows[i].kind == rowThread && (i == 0 || m.rows[i-1].kind != rowThread || m.rows[i-1].thread != m.rows[i].thread)
	}
	for i := m.cursor + dir; i >= 0 && i < len(m.rows); i += dir {
		r := m.rows[i]
		if r.kind == rowFile && m.collapsed[r.file] && len(m.fileThreads[r.file]) > 0 {
			m.collapsed[r.file] = false
			m.rebuild()
			h := m.headerRow(r.file)
			for j := h + 1; j < len(m.rows) && m.rows[j].file == r.file; j++ {
				if m.rows[j].kind == rowThread {
					m.cursor = j
					break
				}
			}
			m.clamp()
			return
		}
		if isThreadStart(i) && (dir > 0 || m.rows[i].thread != m.rows[m.cursor].thread || m.rows[m.cursor].kind != rowThread) {
			m.cursor = i
			m.clamp()
			return
		}
	}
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
		case "]c":
			m.jumpThread(1)
		case "[c":
			m.jumpThread(-1)
		}
		return m, nil
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' && (k != "0" || m.count > 0) {
		m.addCount(k)
		return m, nil
	}
	hadCount := m.count > 0
	n := m.takeCount()
	switch k {
	case "]", "[", "z", "g":
		m.pending = k
	case ":":
		m.commanding, m.input = true, ""
	case "esc":
		if hadCount {
			return m, nil // esc cancels a count
		}
		if m.visual {
			m.visual = false
			return m, nil
		}
		if m.query != "" {
			m.clearSearch()
			return m, nil
		}
		return m, func() tea.Msg { return BackMsg{} }
	case "v":
		if m.visual {
			m.visual = false
		} else {
			m.startVisual()
		}
	case "C":
		return m, m.startLineComment(true)
	case "q", "backspace":
		return m, func() tea.Msg { return BackMsg{} }
	case "/":
		m.prompting, m.input = true, ""
	case "j", "down":
		m.moveLines(n)
	case "k", "up":
		m.moveLines(-n)
	case "ctrl+d", "pgdown", "space":
		m.move(m.bodyRows() / 2)
	case "ctrl+u", "pgup":
		m.move(-m.bodyRows() / 2)
	case "G", "end":
		m.move(len(m.rows))
	case "home":
		m.move(-len(m.rows))
	case "enter":
		if m.cursor < len(m.rows) && m.rows[m.cursor].kind == rowThread {
			ti := m.rows[m.cursor].thread
			m.expanded[ti] = !m.expanded[ti]
			m.rebuildKeepingCursor()
			// Land on the thread's first row.
			for i, r := range m.rows {
				if r.kind == rowThread && r.thread == ti {
					m.cursor = i
					break
				}
			}
			m.clamp()
		} else {
			m.toggleCurrent()
		}
	case "n":
		if m.query != "" {
			m.searchNext(1)
		} else {
			m.jumpThread(1)
		}
	case "N":
		if m.query != "" {
			m.searchNext(-1)
		} else {
			m.jumpThread(-1)
		}
	case "c":
		return m, m.startComment(false)
	case "r":
		return m, m.startComment(true)
	case "e":
		return m, m.editDraft()
	case "D":
		if m.cursor < len(m.rows) && m.rows[m.cursor].kind == rowAnswer {
			return m, m.dismissAnswer()
		}
		m.deleteDraft()
	case "S":
		return m, m.openSubmit()
	case "a", "A":
		req := m.agentRequest(k == "A")
		return m, func() tea.Msg { return req }
	case "x":
		return m, m.toggleResolved()
	case "E":
		return m, m.toggleFull()
	case "?":
		m.help = true
	case "t":
		m.showTree = !m.showTree
		m.rebuildKeepingCursor() // the layout may switch with the pane width
	case "s":
		m.toggleSplit()
	case "w":
		m.toggleWrap()
	case "m":
		cmd := m.toggleViewed()
		return m, cmd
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
	if d > 0 { // past the rest of a wrapped line, or spacing
		for m.cursor < len(m.rows) && m.skipped(m.cursor) {
			m.cursor++
		}
	} else {
		for m.cursor > 0 && m.cursor < len(m.rows) && m.rows[m.cursor].kind == rowBlank {
			m.cursor--
		}
	}
	m.clamp()
}

// skipped reports whether the cursor never rests on row i: wrapped
// continuation rows and blank spacing.
func (m Model) skipped(i int) bool {
	return m.rows[i].seg > 0 || m.rows[i].kind == rowBlank
}

// clamp keeps the cursor on a line's first row and scrolls so the whole
// line under it is visible (as far as the pane allows).
func (m *Model) clamp() {
	m.cursor = max(0, min(m.cursor, len(m.rows)-1))
	// Off blank spacing: onto the file header below it, or back if none.
	for m.cursor+1 < len(m.rows) && m.rows[m.cursor].kind == rowBlank {
		m.cursor++
	}
	for m.cursor > 0 && m.rows[m.cursor].kind == rowBlank {
		m.cursor--
	}
	m.cursor = m.lineStart(m.cursor)
	rows := m.bodyRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
		if m.offset > 0 && m.rows[m.offset-1].kind == rowBlank {
			m.offset-- // scrolling up onto a file: show the space above it
		}
	}
	if end := min(m.lineEnd(m.cursor), m.cursor+rows-1); end >= m.offset+rows {
		m.offset = end - rows + 1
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

// jumpFile moves to the next/previous file header, skipping collapsed
// files, and scrolls it to the top of the view.
func (m *Model) jumpFile(dir int) {
	for i := m.cursor + dir; i >= 0 && i < len(m.rows); i += dir {
		r := m.rows[i]
		if r.kind == rowFile && !m.collapsed[r.file] && (dir > 0 || r.file != m.currentFile()) {
			m.toTop(i)
			return
		}
	}
	if dir < 0 { // already inside the first file: go to its header
		if h := m.headerRow(m.currentFile()); h >= 0 {
			m.toTop(h)
		}
	}
}

// toTop puts the cursor on row i and scrolls it to the top of the view (as
// far as the end of the diff allows).
func (m *Model) toTop(i int) {
	m.cursor, m.offset = i, i
	m.clamp()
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

const headerRows, footerRows = 2, 2 // title bar + rule; rule + keys

func (m Model) bodyRows() int {
	h := m.height - headerRows - footerRows
	if m.composer != nil {
		h -= composerRows
	}
	return max(1, h)
}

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
	boldStyle   = lipgloss.NewStyle().Bold(true)
	refStyle    = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	addStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	delStyle    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	hunkStyle   = lipgloss.NewStyle().Foreground(lipgloss.Cyan).Faint(true)
	fileStyle   = lipgloss.NewStyle().Bold(true)
	cursorSty   = lipgloss.NewStyle().Reverse(true)
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	threadStyle = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
)

// View renders the diff view.
func (m Model) View() string {
	var b strings.Builder
	total, collapsed := m.groupCount()
	head := refStyle.Render(m.opts.Summary.Ref.String()) + " " + boldStyle.Render(m.opts.Summary.Title)
	info := ""
	if len(m.files) > 0 {
		v, n := m.progress()
		info = progressBar(v, n) + " " + style.Dim(fmt.Sprintf("%d/%d viewed", v, n))
	}
	if total > 0 {
		info += style.Dim(fmt.Sprintf(" · %d collapsed", collapsed))
	}
	if n := len(m.review.Drafts); n > 0 {
		info += style.Dim(" · ") + draftStyle.Render(fmt.Sprintf("%d pending", n))
	}
	b.WriteString(style.TitleBar(head, info, m.width) + "\n" + style.Rule(m.width) + "\n")

	rows := m.bodyRows()
	var body []string
	switch {
	case m.loading:
		body = []string{style.Dim("Loading diff…")}
	case m.err != nil && m.localLoading:
		body = []string{style.Dim("The forge didn't return the diff (" + m.err.Error() + ") · fetching it with git…")}
	case m.err != nil:
		body = []string{errStyle.Render("Could not load diff: " + m.err.Error()), "", style.Dim("q to go back · o to open in browser")}
	case len(m.files) == 0:
		body = []string{style.Dim("No file changes.")}
	case m.help:
		body = m.renderHelp(rows)
	case m.submit != nil:
		body = m.renderSubmit(rows)
	default:
		body = m.renderPanes(rows)
	}
	for i := range rows {
		if i < len(body) {
			b.WriteString(body[i])
		}
		b.WriteString("\n")
	}
	if m.composer != nil {
		for _, l := range m.renderComposer() {
			b.WriteString(ansi.Truncate(l, m.width, "") + "\n")
		}
	}

	var footer string // a prompt or message; the keys otherwise
	switch {
	case m.prompting:
		footer = "/" + m.input + "█"
	case m.commanding:
		footer = ":" + m.input + "█"
	case m.count > 0:
		footer = fmt.Sprintf("%d  (j/k moves %d lines · esc cancels)", m.count, m.count)
	case m.visual && m.status == "":
		footer = "-- VISUAL -- j/k extend · c comment · C suggest · esc cancel"
	case m.status != "":
		footer = m.status
	case m.query != "":
		footer = m.searchStatus(false)
	}
	if footer == "" {
		footer = style.Hints(shortHelp)
	} else {
		footer = style.Dim(" " + footer)
	}
	b.WriteString(style.Rule(m.width) + "\n")
	b.WriteString(ansi.Truncate(footer, m.width, "…"))
	return b.String()
}

// progressBar shows how many of n files are viewed: ▮ green per viewed
// share, ▯ for the rest, at most 10 cells.
func progressBar(viewed, n int) string {
	if n <= 0 {
		return ""
	}
	cells := min(n, 10)
	done := viewed * cells / n
	if viewed > 0 && done == 0 {
		done = 1
	}
	return addStyle.Render(strings.Repeat("▮", done)) + style.Dim(strings.Repeat("▯", cells-done))
}

func (m Model) diffWidth() int {
	if tw := m.treeWidth(); tw > 0 {
		return m.width - tw - 1
	}
	return m.width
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
	curEnd := m.lineEnd(m.cursor)
	for i := m.offset; i < end; i++ {
		atCursor := i >= m.cursor && i <= curEnd
		line := m.renderRow(m.rows[i], dw, atCursor)
		if !atCursor && m.inSelection(i) {
			line = draftStyle.Render("▌") + ansi.TruncateLeft(line, 1, "")
		}
		diffLines = append(diffLines, line)
	}
	if tw == 0 {
		return diffLines
	}
	tree := m.renderTree(tw, rows)
	out := make([]string, rows)
	sep := style.Dim("│")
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
	return style.Dim("M")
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
			entries = append(entries, entry{style.Dim(fmt.Sprintf("Collapsed (%d)", total)), -1})
		}
		f := m.files[fi]
		mark, styledMark := " ", " "
		if m.viewed[fi] {
			mark, styledMark = "✓", addStyle.Render("✓")
		}
		name := leftTruncate(f.Path(), w-4)
		text := styledMark + statusLetter(f.Status) + " " + name
		if m.collapsed[fi] {
			text = styledMark + statusLetter(f.Status) + " " + style.Dim(name)
		}
		if fi == cur {
			text = lipgloss.NewStyle().Bold(true).Background(style.RaisedBG(m.opts.Dark)).Render(pad(mark+string(statusRune(f.Status))+" "+name, w))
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
		if n := len(m.fileThreads[r.file]); n > 0 {
			tag += fmt.Sprintf("  💬 %d", n)
		}
		if n := m.fileDraftCount(r.file); n > 0 {
			tag += fmt.Sprintf("  ✎ %d", n)
		}
		if _, ok := m.full[r.file]; ok {
			tag += "  [full file]"
		}
		switch {
		case m.viewed[r.file]:
			tag += "  ✓ viewed"
		case m.collapsed[r.file]:
			tag += "  [collapsed]"
		}
		plain = fmt.Sprintf("%s %s  %s%s", arrow, name, counts, tag)
		if m.collapsed[r.file] {
			styled = style.Dim(plain)
		} else {
			// A shaded band across the pane marks where each file starts.
			bg := style.SubtleBG(m.opts.Dark)
			on := func(st lipgloss.Style, s string) string { return st.Background(bg).Render(s) }
			plainSt := lipgloss.NewStyle()
			styled = on(fileStyle, arrow+" "+name) + on(plainSt, "  ") + on(addStyle, fmt.Sprintf("+%d", f.Additions)) +
				on(plainSt, " ") + on(delStyle, fmt.Sprintf("−%d", f.Deletions)) + on(threadStyle, tag)
			if fill := w - ansi.StringWidth(plain); fill > 0 {
				styled += on(plainSt, strings.Repeat(" ", fill))
			}
		}
	case rowHunk:
		plain = r.text
		styled = style.Faint(hunkStyle, ansi.Truncate(plain, w, "…"))
	case rowNote:
		plain = "  " + r.text
		styled = style.Dim(plain)
	case rowLine:
		l := r.line
		mark := " "
		switch l.Kind {
		case diff.Add:
			mark = "+"
		case diff.Del:
			mark = "-"
		}
		text := expandTabs(l.Text)
		gutter := unifiedGutter(l)
		code := m.highlighted(r.file, r.hunk, r.li, text)
		if m.wrap {
			breaks := unifiedBreaks(l, w)
			text, code = segment(text, breaks, r.seg), segment(code, breaks, r.seg)
			if r.seg > 0 { // continuation: no line numbers or mark
				gutter, mark = strings.Repeat(" ", len(gutter)), " "
			}
		}
		plain = gutter + mark + text
		markStyle := lipgloss.NewStyle()
		switch l.Kind {
		case diff.Add:
			markStyle = addStyle
		case diff.Del:
			markStyle = delStyle
		}
		if bg := m.lineBG(l.Kind); bg != nil {
			markStyle = markStyle.Background(bg)
		}
		styled = style.Dim(gutter) + markStyle.Render(mark) + code
		// Extend the add/remove background to the pane edge.
		if bg := m.lineBG(l.Kind); bg != nil {
			if fill := w - ansi.StringWidth(plain); fill > 0 {
				styled += lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", fill))
			}
		}
	case rowPair:
		return m.renderPair(r, w, selected)
	case rowDraft:
		return m.renderDraftRow(r, w, selected)
	case rowAnswer:
		return m.renderAnswerRow(r, w, selected)
	case rowBlank:
		return ""
	case rowThread:
		plain = strings.Repeat(" ", threadIndent) + "┃ " + ansi.Strip(r.text)
		bar := threadStyle.Render("┃ ")
		text := r.text
		if strings.HasPrefix(text, "💬") || strings.HasPrefix(text, "↳") {
			text = boldStyle.Render(text)
		}
		if m.threads[r.thread].Resolved {
			bar, text = style.Dim("┃ "), style.Dim(ansi.Strip(r.text))
		}
		styled = strings.Repeat(" ", threadIndent) + bar + text
	}
	if selected {
		return cursorSty.Render(pad(ansi.Truncate(plain, w, "…"), w))
	}
	return ansi.Truncate(styled, w, "…")
}

// lineBG is the background behind added/removed lines, tuned for the
// terminal's light or dark theme and its color support. 256-color
// terminals (e.g. macOS Terminal) get palette greens/reds: rounding the
// true-color values would turn them gray. 16-color terminals get none;
// the +/- marks still show the change.
func (m Model) lineBG(k diff.LineKind) color.Color {
	if k == diff.Context {
		return nil
	}
	add := k == diff.Add
	switch m.opts.Profile {
	case colorprofile.TrueColor, colorprofile.Unknown:
		switch {
		case add && m.opts.Dark:
			return lipgloss.Color("#1a4428")
		case add:
			return lipgloss.Color("#d1f8d9")
		case m.opts.Dark:
			return lipgloss.Color("#532426")
		default:
			return lipgloss.Color("#ffd7d5")
		}
	case colorprofile.ANSI256:
		switch {
		case add && m.opts.Dark:
			return lipgloss.Color("22") // #005f00
		case add:
			return lipgloss.Color("194") // #d7ffd7
		case m.opts.Dark:
			return lipgloss.Color("52") // #5f0000
		default:
			return lipgloss.Color("224") // #ffd7d7
		}
	}
	return nil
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
