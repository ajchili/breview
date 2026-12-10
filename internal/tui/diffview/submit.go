package diffview

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/tui/style"
)

// Submit dialog: `S` opens it over the diff. It holds the review summary
// and the verdict (Comment / Approve / Request changes). tab moves between
// the summary and the verdict, ctrl+s submits, esc closes (the summary is
// kept as a draft). Drafts are cleared only after the forge accepts them;
// ones that fail stay, marked, for a retry.

type submitDialog struct {
	ta        textarea.Model
	verdicts  []forge.Verdict
	choice    int
	onVerdict bool // focus is on the verdict list
	busy      bool
	err       string
	// staleConfirmed is set once the user has seen the stale-head warning
	// and pressed ctrl+s again.
	staleConfirmed bool
}

type submittedMsg struct {
	seq uint64
	res forge.SubmitResult
	err error
}

var verdictLabels = map[forge.Verdict]string{
	forge.VerdictComment:        "Comment",
	forge.VerdictApprove:        "Approve",
	forge.VerdictRequestChanges: "Request changes",
}

func (m Model) submitter() forge.ReviewSubmitter {
	s, _ := m.opts.Provider.(forge.ReviewSubmitter)
	return s
}

// isAuthor reports whether the signed-in user opened the change; forges
// reject approving or requesting changes on your own change.
func (m Model) isAuthor() bool {
	u := m.opts.Provider.Account().Username
	return u != "" && strings.EqualFold(u, m.opts.Summary.Author)
}

// stale reports whether the change has moved since drafting started.
func (m Model) stale() bool {
	return m.opts.Change != nil && m.review.HeadSHA != "" && len(m.review.Drafts) > 0 &&
		m.review.HeadSHA != m.opts.Change.HeadSHA
}

func (m *Model) openSubmit() tea.Cmd {
	switch {
	case !m.canComment():
		m.status = "Reviewing is unavailable (no draft storage)"
		return nil
	case m.submitter() == nil:
		m.status = "Submitting reviews isn't supported for this forge"
		return nil
	}
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = "┃ "
	ta.Placeholder = "Review summary (markdown, optional for Approve)"
	ta.SetWidth(max(20, m.width-4))
	ta.SetHeight(max(3, min(10, m.height-14)))
	ta.SetValue(m.review.Body)
	ta.Focus()
	d := &submitDialog{ta: ta, verdicts: []forge.Verdict{forge.VerdictComment}}
	if !m.isAuthor() {
		d.verdicts = append(d.verdicts, forge.VerdictApprove, forge.VerdictRequestChanges)
	}
	m.submit = d
	return textarea.Blink
}

func (m Model) handleSubmitKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	d := m.submit
	if d.busy {
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.review.Body = d.ta.Value()
		m.saveDrafts()
		m.submit = nil
		return m, nil
	case "ctrl+s":
		return m.trySubmit()
	case "tab", "shift+tab":
		d.onVerdict = !d.onVerdict
		if d.onVerdict {
			d.ta.Blur()
			return m, nil
		}
		return m, d.ta.Focus()
	}
	if d.onVerdict {
		switch msg.String() {
		case "j", "down", "l", "right":
			d.choice = (d.choice + 1) % len(d.verdicts)
		case "k", "up", "h", "left":
			d.choice = (d.choice + len(d.verdicts) - 1) % len(d.verdicts)
		case "enter":
			return m.trySubmit()
		}
		return m, nil
	}
	var cmd tea.Cmd
	d.ta, cmd = d.ta.Update(msg)
	d.staleConfirmed = false
	return m, cmd
}

func (m Model) trySubmit() (Model, tea.Cmd) {
	d := m.submit
	body := strings.TrimSpace(d.ta.Value())
	verdict := d.verdicts[d.choice]
	if verdict != forge.VerdictApprove && body == "" && len(m.review.Drafts) == 0 {
		d.err = "Write a summary or some comments first"
		return m, nil
	}
	if m.stale() && !d.staleConfirmed {
		d.staleConfirmed = true
		d.err = "" // the warning is shown; a second ctrl+s confirms
		return m, nil
	}
	m.review.Body = d.ta.Value()
	m.saveDrafts()
	d.busy, d.err = true, ""

	sub := forge.ReviewSubmission{Body: body, Verdict: verdict, Drafts: append([]forge.Draft(nil), m.review.Drafts...)}
	if c := m.opts.Change; c != nil {
		sub.HeadSHA, sub.BaseSHA, sub.StartSHA = c.HeadSHA, c.BaseSHA, c.StartSHA
	}
	if m.review.HeadSHA != "" {
		sub.HeadSHA = m.review.HeadSHA // anchor comments to the commit they were written on
	}
	s, ref, seq := m.submitter(), m.opts.Summary.Ref, m.seq
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := s.SubmitReview(ctx, ref, sub)
		return submittedMsg{seq, res, err}
	}
}

// applySubmitted clears what went through and keeps what failed.
func (m *Model) applySubmitted(msg submittedMsg) tea.Cmd {
	d := m.submit
	if msg.err != nil {
		if d != nil {
			d.busy, d.err = false, "Not submitted: "+msg.err.Error()
		}
		return nil
	}
	var kept []forge.Draft
	for _, dr := range m.review.Drafts {
		if e, failed := msg.res.Failed[dr.ID]; failed {
			dr.Error = e
			kept = append(kept, dr)
		}
	}
	m.review.Drafts = kept
	m.review.Body = ""
	m.review.HeadSHA = ""
	m.saveDrafts()
	m.submit = nil
	m.status = "Review submitted"
	if len(kept) > 0 {
		m.status += fmt.Sprintf(" · %d comment(s) failed and were kept as drafts (S to retry)", len(kept))
	}
	if msg.res.VerdictError != "" {
		m.status += " · " + msg.res.VerdictError
	}
	m.rebuildKeepingCursor()
	// Reload threads so the posted comments appear.
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		ts, err := p.ListThreads(context.Background(), ref)
		return threadsMsg{seq, ts, err}
	}
}

func (m Model) renderSubmit(rows int) []string {
	d := m.submit
	out := []string{draftStyle.Bold(true).Render("Submit review"), ""}
	n := len(m.review.Drafts)
	out = append(out, fmt.Sprintf("%d pending comment(s) will be posted with this review.", n), "")
	if m.stale() {
		out = append(out, errStyle.Render(fmt.Sprintf(
			"⚠ New commits since you started drafting (%s → %s). Comments will be anchored to %s and may show as outdated.",
			short(m.review.HeadSHA), short(m.opts.Change.HeadSHA), short(m.review.HeadSHA))))
		if d.staleConfirmed {
			out = append(out, errStyle.Render("Press ctrl+s again to submit anyway, or esc to go back and check."))
		}
		out = append(out, "")
	}
	out = append(out, "Summary")
	out = append(out, strings.Split(d.ta.View(), "\n")...)
	out = append(out, "", "Verdict")
	for i, v := range d.verdicts {
		mark := "( )"
		if i == d.choice {
			mark = "(•)"
		}
		line := fmt.Sprintf("  %s %s", mark, verdictLabels[v])
		if d.onVerdict && i == d.choice {
			line = cursorSty.Render(line)
		}
		out = append(out, line)
	}
	if m.isAuthor() {
		out = append(out, style.Dim("  Approve and Request changes aren't available on your own change."))
	}
	out = append(out, "")
	switch {
	case d.busy:
		out = append(out, style.Dim("Submitting…"))
	case d.err != "":
		out = append(out, errStyle.Render(d.err))
	}
	out = append(out, style.Dim("tab summary/verdict · j/k choose · ctrl+s submit · esc close (summary is kept)"))
	if len(out) > rows {
		out = out[:rows]
	}
	return out
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
