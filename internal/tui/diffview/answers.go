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
}

// answerAnchors indexes a file's answers by the line they're on; the rest
// of its answers (line not in the diff) are unplaced.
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
	for i, a := range m.answers {
		p := a.Position
		if p == nil || (p.Path != f.NewPath && p.Path != f.OldPath) {
			continue
		}
		if k := (anchor{p.Side, p.Line}); visible[k] {
			at[k] = append(at[k], i)
		} else {
			unplaced = append(unplaced, i)
		}
	}
	return at, unplaced
}

// topAnswers are answers drawn above the diff: about the whole change, or
// about a file that isn't in it or is collapsed.
func (m Model) topAnswers() []int {
	shown := map[string]bool{}
	for fi, f := range m.files {
		if fi < len(m.collapsed) && !m.collapsed[fi] {
			shown[f.NewPath], shown[f.OldPath] = true, true
		}
	}
	var out []int
	for i, a := range m.answers {
		if a.Position == nil || !shown[a.Position.Path] {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) appendAnswer(fi, ai int) {
	for _, text := range m.answerLines(ai) {
		m.rows = append(m.rows, row{kind: rowAnswer, file: fi, answer: ai, text: text})
	}
}

func (m Model) answerLines(ai int) []string {
	a := m.answers[ai]
	w := max(20, m.diffWidth()-threadIndent-3)
	head := "🤖 " + a.Agent
	if !a.AskedAt.IsZero() {
		head += " · " + shortAgo(m.opts.Now().Sub(a.AskedAt))
	}
	if a.Position == nil && a.Focus == "" {
		head += " · about the whole change"
	} else if a.Position != nil {
		head += " · " + describe(a.Position)
	}
	if m.opts.Change != nil && a.HeadSHA != "" && a.HeadSHA != m.opts.Change.HeadSHA {
		head += " · on an older commit"
	}
	head += " · D dismiss"
	out := []string{head}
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
		out = append(out, wrap(a.Text, w)...)
	}
	return out
}

func (m Model) renderAnswerRow(r row, w int, selected bool) string {
	plain := strings.Repeat(" ", threadIndent) + "┃ " + r.text
	if selected {
		return cursorSty.Render(pad(ansi.Truncate(plain, w, "…"), w))
	}
	a := m.answers[r.answer]
	text := r.text
	switch {
	case strings.HasPrefix(text, "🤖"):
		text = answerStyle.Bold(true).Render(text)
	case strings.HasPrefix(text, "Q: "):
		text = boldStyle.Render(text)
	case a.Pending && strings.HasPrefix(text, "thinking"):
		text = answerStyle.Render(text)
	case a.Error != "":
		text = answerErrStyle.Render(text)
	}
	return ansi.Truncate(strings.Repeat(" ", threadIndent)+answerStyle.Render("┃ ")+text, w, "…")
}

// dismissAnswer deletes the answer under the cursor.
func (m *Model) dismissAnswer() tea.Cmd {
	r := m.rows[m.cursor]
	id := m.answers[r.answer].ID
	ref := m.opts.Summary.Ref
	if err := m.opts.Answers.Update(ref, func(as []state.Answer) []state.Answer {
		out := as[:0]
		for _, a := range as {
			if a.ID != id {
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
func (m Model) agentRequest(interactive bool) agent.Request {
	req := agent.Request{Summary: m.opts.Summary, Change: m.opts.Change, Interactive: interactive}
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
