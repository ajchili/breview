package diffview

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui/style"
)

// Draft comments: `c` drafts a comment on the line under the cursor, `r`
// a reply to the thread under it. Drafts are saved locally right away
// (state.Drafts) and shown in the diff with a "pending" header; `e` edits
// and `D` deletes the draft under the cursor. Nothing is posted until the
// review is submitted.

// composer is the open comment editor.
type composer struct {
	ta       textarea.Model
	kind     forge.DraftKind
	pos      *forge.Position
	threadID string
	editID   string // non-empty when editing an existing draft
	title    string
	orig     string
	// confirmDiscard is set after esc on edited text; a second esc
	// discards.
	confirmDiscard bool
	// preview holds the rendered markdown while previewing (ctrl+p).
	preview string
}

const composerRows = 8 // title + textarea + hint

var draftStyle = lipgloss.NewStyle().Foreground(lipgloss.Magenta)

// loadDrafts reads the pending review. A read error disables commenting
// for this view rather than risking overwriting the file.
func (m *Model) loadDrafts() {
	if m.opts.Drafts == nil {
		return
	}
	p, err := m.opts.Drafts.Load(m.opts.Summary.Ref)
	if err != nil {
		m.draftsErr = err
		m.status = "Could not read drafts (commenting disabled): " + err.Error()
		return
	}
	m.review = p
}

func (m *Model) saveDrafts() {
	if m.review.HeadSHA == "" && m.opts.Change != nil {
		m.review.HeadSHA = m.opts.Change.HeadSHA
	}
	if m.review.Empty() {
		m.review.HeadSHA = ""
	}
	if err := m.opts.Drafts.Save(m.opts.Summary.Ref, m.review); err != nil {
		m.status = "Could not save drafts: " + err.Error()
	}
}

func (m Model) canComment() bool {
	switch {
	case m.opts.Drafts == nil:
		return false
	case m.draftsErr != nil:
		return false
	}
	return true
}

// linePosition is the comment anchor for the line row under the cursor.
// In side-by-side rows the new side wins when both exist.
func (m Model) linePosition(r row) (*forge.Position, bool) {
	var l diff.Line
	switch r.kind {
	case rowLine:
		l = r.line
	case rowPair:
		li := r.li2
		if li < 0 {
			li = r.li
		}
		l = m.files[r.file].Hunks[r.hunk].Lines[li]
	default:
		return nil, false
	}
	f := m.files[r.file]
	path, oldPath := f.Path(), f.OldPath
	if oldPath == "" {
		oldPath = path
	}
	switch l.Kind {
	case diff.Del:
		return &forge.Position{Path: path, OldPath: oldPath, Side: forge.SideOld, Line: l.Old}, true
	case diff.Context:
		return &forge.Position{Path: path, OldPath: oldPath, Side: forge.SideNew, Line: l.New, OldLine: l.Old}, true
	}
	return &forge.Position{Path: path, OldPath: oldPath, Side: forge.SideNew, Line: l.New}, true
}

func newComposer(title, body string, width int) *composer {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = "┃ "
	ta.Placeholder = "Leave a comment (markdown)"
	ta.SetWidth(max(20, width-2))
	ta.SetHeight(composerRows - 2)
	ta.SetValue(body)
	ta.Focus()
	return &composer{ta: ta, title: title, orig: body}
}

// startComment opens the composer for the row under the cursor: a reply
// on a thread, an edit on a draft, a new comment on a line.
func (m *Model) startComment(reply bool) tea.Cmd {
	if !m.canComment() {
		if m.status == "" {
			m.status = "Commenting is unavailable (no draft storage)"
		}
		return nil
	}
	if m.cursor >= len(m.rows) {
		return nil
	}
	r := m.rows[m.cursor]
	switch {
	case reply:
		if r.kind != rowThread {
			m.status = "r replies to the comment thread under the cursor"
			return nil
		}
		t := m.threads[r.thread]
		m.composer = newComposer(fmt.Sprintf("Reply to @%s on %s", t.Comments[0].Author, t.Path), "", m.width)
		m.composer.kind, m.composer.threadID = forge.DraftReply, t.ID
	default:
		return m.startLineComment(false)
	}
	m.clamp()
	return textarea.Blink
}

// editDraft opens the composer on the draft under the cursor.
func (m *Model) editDraft() tea.Cmd {
	if m.cursor >= len(m.rows) || m.rows[m.cursor].kind != rowDraft || !m.canComment() {
		m.status = "e edits the draft under the cursor"
		return nil
	}
	d := m.review.Drafts[m.rows[m.cursor].draft]
	m.composer = newComposer("Edit draft", d.Body, m.width)
	m.composer.kind, m.composer.pos, m.composer.threadID, m.composer.editID = d.Kind, d.Position, d.ThreadID, d.ID
	m.clamp()
	return textarea.Blink
}

func (m *Model) deleteDraft() {
	if m.cursor >= len(m.rows) || m.rows[m.cursor].kind != rowDraft || !m.canComment() {
		m.status = "D deletes the draft under the cursor"
		return
	}
	i := m.rows[m.cursor].draft
	m.review.Drafts = append(m.review.Drafts[:i], m.review.Drafts[i+1:]...)
	m.saveDrafts()
	m.status = "Draft deleted"
	m.rebuildKeepingCursor()
}

func (m Model) handleComposerKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	c := m.composer
	switch msg.String() {
	case "ctrl+s":
		m.saveComposer()
		return m, nil
	case "ctrl+e":
		return m, m.openEditor()
	case "ctrl+p":
		m.togglePreview()
		return m, nil
	case "esc":
		if c.ta.Value() == c.orig || c.confirmDiscard {
			m.composer = nil
			m.status = ""
			m.clamp()
			return m, nil
		}
		c.confirmDiscard = true
		m.status = "Unsaved comment · ctrl+s to save · esc again to discard"
		return m, nil
	}
	if c.preview != "" {
		return m, nil // read-only while previewing
	}
	c.confirmDiscard = false
	var cmd tea.Cmd
	c.ta, cmd = c.ta.Update(msg)
	return m, cmd
}

func (m *Model) saveComposer() {
	c := m.composer
	body := strings.TrimSpace(c.ta.Value())
	m.composer = nil
	m.status = ""
	switch {
	case body == "" && c.editID == "":
		m.clamp()
		return
	case c.editID != "":
		for i, d := range m.review.Drafts {
			if d.ID != c.editID {
				continue
			}
			if body == "" {
				m.review.Drafts = append(m.review.Drafts[:i], m.review.Drafts[i+1:]...)
				m.status = "Draft deleted"
			} else {
				m.review.Drafts[i].Body = body
				m.review.Drafts[i].Error = ""
			}
			break
		}
	default:
		m.review.Drafts = append(m.review.Drafts, forge.Draft{
			ID: state.NewID(), Kind: c.kind, Position: c.pos, ThreadID: c.threadID,
			Body: body, CreatedAt: m.opts.Now(),
		})
	}
	m.saveDrafts()
	m.rebuildKeepingCursor()
}

// draftAnchors indexes inline drafts of a file by anchor, and reply
// drafts by thread ID.
func (m Model) draftAnchors(fi int) (inline map[anchor][]int, unplaced []int) {
	f := m.files[fi]
	inline = map[anchor][]int{}
	visible := map[anchor]bool{}
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			for _, a := range lineAnchors(l) {
				visible[a] = true
			}
		}
	}
	for i, d := range m.review.Drafts {
		if d.Kind != forge.DraftInline || d.Position == nil || (d.Position.Path != f.NewPath && d.Position.Path != f.OldPath) {
			continue
		}
		a := anchor{d.Position.Side, d.Position.Line}
		if visible[a] {
			inline[a] = append(inline[a], i)
		} else {
			unplaced = append(unplaced, i)
		}
	}
	return inline, unplaced
}

func (m Model) replyDrafts(threadID string) []int {
	var out []int
	for i, d := range m.review.Drafts {
		if d.Kind == forge.DraftReply && d.ThreadID == threadID {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) appendDraft(fi, di int) {
	for _, text := range m.draftLines(di) {
		m.rows = append(m.rows, row{kind: rowDraft, file: fi, draft: di, text: text})
	}
}

func (m Model) draftLines(di int) []string {
	d := m.review.Drafts[di]
	head := "✎ pending"
	if d.Kind == forge.DraftReply {
		head = "✎ pending reply"
	}
	if p := d.Position; p != nil && p.IsRange() {
		head += fmt.Sprintf(" · lines %d–%d", p.StartLine, p.Line)
	}
	if strings.Contains(d.Body, "```suggestion") {
		head += " · suggestion"
	}
	if d.Error != "" {
		head += " · ⚠ failed to post: " + d.Error
	}
	head += " · e edit · D delete"
	out := []string{head}
	w := max(20, m.diffWidth()-threadIndent-3)
	out = append(out, wrap(d.Body, w)...)
	return out
}

func (m Model) fileDraftCount(fi int) int {
	f := m.files[fi]
	ids := map[string]bool{}
	for _, ti := range m.fileThreads[fi] {
		ids[m.threads[ti].ID] = true
	}
	n := 0
	for _, d := range m.review.Drafts {
		switch {
		case d.Kind == forge.DraftInline && d.Position != nil && (d.Position.Path == f.NewPath || d.Position.Path == f.OldPath):
			n++
		case d.Kind == forge.DraftReply && ids[d.ThreadID]:
			n++
		}
	}
	return n
}

func (m Model) renderDraftRow(r row, w int, selected bool) string {
	plain := strings.Repeat(" ", threadIndent) + "┃ " + r.text
	if selected {
		return cursorSty.Render(pad(ansi.Truncate(plain, w, "…"), w))
	}
	text := r.text
	if strings.HasPrefix(text, "✎") {
		text = draftStyle.Bold(true).Render(text)
	}
	return ansi.Truncate(strings.Repeat(" ", threadIndent)+draftStyle.Render("┃ ")+text, w, "…")
}

func (m Model) renderComposer() []string {
	c := m.composer
	title := draftStyle.Bold(true).Render("✎ " + c.title)
	hint := style.Dim("ctrl+s save · ctrl+e $EDITOR · ctrl+p preview · esc cancel")
	body := strings.Split(c.ta.View(), "\n")
	if c.preview != "" {
		hint = style.Dim("preview · ctrl+p edit · ctrl+s save · esc cancel")
		body = strings.Split(c.preview, "\n")
		// Keep the panel's height fixed.
		for len(body) < composerRows-2 {
			body = append(body, "")
		}
		body = body[:composerRows-2]
	}
	lines := []string{title}
	lines = append(lines, body...)
	lines = append(lines, hint)
	return lines
}

// orphanDrafts are drafts with nowhere to be drawn: replies to threads
// that aren't shown (or didn't load) and comments on files not in the
// diff. They're listed at the top so they can still be edited or deleted.
func (m Model) orphanDrafts() []int {
	paths := map[string]bool{}
	for _, f := range m.files {
		paths[f.NewPath], paths[f.OldPath] = true, true
	}
	shown := map[string]bool{}
	for fi := range m.files {
		for _, ti := range m.fileThreads[fi] {
			shown[m.threads[ti].ID] = true
		}
	}
	var out []int
	for i, d := range m.review.Drafts {
		switch {
		case d.Kind == forge.DraftReply && !shown[d.ThreadID]:
			out = append(out, i)
		case d.Kind == forge.DraftInline && (d.Position == nil || !paths[d.Position.Path]):
			out = append(out, i)
		}
	}
	return out
}
