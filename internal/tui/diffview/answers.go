package diffview

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

// Agent answers: questions asked with `a` and the agent's replies, drawn
// under the line they're about (like threads), or at the top of the diff
// when they're about the whole change or a line that isn't shown.

var (
	answerStyle    = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan)
	answerErrStyle = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

func (m *Model) loadAnswers() {
	if m.opts.Answers == nil {
		return
	}
	m.answers = m.opts.Answers.Load(m.opts.Summary.Ref)
	m.convos = state.Threads(m.answers)
}

// convoAnswer is a conversation's first answer, which says where it goes.
func (m Model) convoAnswer(ci int) state.Answer { return m.answers[m.convos[ci][0]] }

// answerAnchors indexes a file's conversations by the line they're on; the
// rest of its conversations (line not in the diff) are unplaced.
func (m Model) answerAnchors(fi int) (at map[anchor][]int, unplaced []int) {
	f := m.files[fi]
	at = map[anchor][]int{}
	visible := map[anchor]bool{}
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			for _, a := range lineAnchors(l) {
				visible[a] = true
			}
		}
	}
	for ci := range m.convos {
		p := m.convoAnswer(ci).Position
		if p == nil || (p.Path != f.NewPath && p.Path != f.OldPath) {
			continue
		}
		if k := (anchor{p.Side, p.Line}); visible[k] {
			at[k] = append(at[k], ci)
		} else {
			unplaced = append(unplaced, ci)
		}
	}
	return at, unplaced
}

// topAnswers are conversations drawn above the diff: about the whole
// change, or about a file that isn't in it or is collapsed.
func (m Model) topAnswers() []int {
	shown := map[string]bool{}
	for fi, f := range m.files {
		if fi < len(m.collapsed) && !m.collapsed[fi] {
			shown[f.NewPath], shown[f.OldPath] = true, true
		}
	}
	var out []int
	for ci := range m.convos {
		if p := m.convoAnswer(ci).Position; p == nil || !shown[p.Path] {
			out = append(out, ci)
		}
	}
	return out
}

// appendAnswer adds conversation ci's rows: its first answer, then each
// follow-up below it like a chat.
func (m *Model) appendAnswer(fi, ci int) {
	for _, ai := range m.convos[ci] {
		for _, text := range m.answerLines(ai) {
			m.rows = append(m.rows, row{kind: rowAnswer, file: fi, answer: ai, text: text})
		}
	}
}

func (m Model) answerLines(ai int) []string {
	a := m.answers[ai]
	w := max(20, m.diffWidth()-threadIndent-3)
	var out []string
	if a.Parent == "" {
		head := "🤖 " + a.Agent
		if !a.AskedAt.IsZero() {
			head += " · " + shortAgo(m.opts.Now().Sub(a.AskedAt))
		}
		if a.Position == nil && a.Focus == "" {
			head += " · about the whole change"
		} else if a.Position != nil {
			head += " · " + describe(a.Position)
		}
		if m.olderCommit(a) {
			head += " · on an older commit"
		}
		out = append(out, head+" · a follow up · D dismiss")
	} else {
		sep := "── follow-up"
		if !a.AskedAt.IsZero() {
			sep += " · " + shortAgo(m.opts.Now().Sub(a.AskedAt))
		}
		if m.olderCommit(a) {
			sep += " · on an older commit"
		}
		out = append(out, "", sep)
	}
	q := a.Question
	if q == "" {
		q = "(explain this)"
	}
	out = append(out, wrap("Q: "+q, w)...)
	switch {
	case a.Pending:
		out = append(out, "thinking… keep reviewing, the answer will appear here")
	case a.Error != "":
		out = append(out, wrap("⚠ "+a.Error, w)...)
	default:
		out = append(out, "")
		out = append(out, m.markdownLines(a.Text, w)...)
	}
	return out
}

func (m Model) olderCommit(a state.Answer) bool {
	return m.opts.Change != nil && a.HeadSHA != "" && a.HeadSHA != m.opts.Change.HeadSHA
}

func (m Model) renderAnswerRow(r row, w int, selected bool) string {
	plain := strings.Repeat(" ", threadIndent) + "┃ " + ansi.Strip(r.text)
	if selected {
		return cursorSty.Render(pad(ansi.Truncate(plain, w, "…"), w))
	}
	a := m.answers[r.answer]
	text := r.text
	switch {
	case strings.HasPrefix(text, "🤖"):
		text = answerStyle.Bold(true).Render(text)
	case strings.HasPrefix(text, "── follow-up"):
		text = answerStyle.Render(text)
	case strings.HasPrefix(text, "Q: "):
		text = boldStyle.Render(text)
	case a.Pending && strings.HasPrefix(text, "thinking"):
		text = answerStyle.Render(text)
	case a.Error != "":
		text = answerErrStyle.Render(text)
	}
	return ansi.Truncate(strings.Repeat(" ", threadIndent)+answerStyle.Render("┃ ")+text, w, "…")
}

// dismissAnswer deletes the conversation under the cursor.
func (m *Model) dismissAnswer() tea.Cmd {
	r := m.rows[m.cursor]
	id := state.ThreadID(m.answers[r.answer])
	ref := m.opts.Summary.Ref
	if err := m.opts.Answers.Update(ref, func(as []state.Answer) []state.Answer {
		out := as[:0]
		for _, a := range as {
			if state.ThreadID(a) != id {
				out = append(out, a)
			}
		}
		return out
	}); err != nil {
		m.status = "Couldn't dismiss the answer: " + err.Error()
		return nil
	}
	m.status = "Answer dismissed"
	return func() tea.Msg { return agent.AnswersChanged{Ref: ref} }
}

// agentRequest is the question for `a` (inline) or `A` (interactive): about
// the selection or line under the cursor, else the file, else the change.
//
// On an answer, `a` follows up on its conversation, and the reply joins it.
func (m Model) agentRequest(interactive bool) agent.Request {
	req := agent.Request{Summary: m.opts.Summary, Change: m.opts.Change, Interactive: interactive}
	if m.cursor < len(m.rows) && m.rows[m.cursor].kind == rowAnswer {
		a := m.answers[m.rows[m.cursor].answer]
		id := state.ThreadID(a)
		for _, b := range m.answers {
			if b.ID == id {
				a = b // the first answer, which has the position
			}
		}
		req.Position, req.Focus = a.Position, a.Focus
		if !interactive {
			req.Thread = id
		}
		return req
	}
	if rows, err := m.selectedRows(); err == nil {
		pos := m.rangePosition(rows)
		req.Position = pos
		side := "new version"
		if pos.Side == forge.SideOld {
			side = "old version (before the change)"
		}
		if pos.IsRange() {
			req.Focus = fmt.Sprintf("%s, lines %d–%d of the %s", pos.Path, pos.StartLine, pos.Line, side)
		} else {
			req.Focus = fmt.Sprintf("%s, line %d of the %s", pos.Path, pos.Line, side)
		}
		return req
	}
	if f := m.currentFile(); f >= 0 && f < len(m.files) {
		req.Focus = m.files[f].Path()
	}
	return req
}
