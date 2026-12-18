// Package detail is the TUI view for one pull/merge request: description,
// state, reviewers and CI checks.
package detail

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui/style"
)

// BackMsg asks the parent to return to the inbox.
type BackMsg struct{}

// OpenDiffMsg asks the parent to show the change's diff. Change is nil if
// it hasn't loaded.
type OpenDiffMsg struct {
	Summary forge.ChangeSummary
	Change  *forge.Change
}

// Options configures the detail view.
type Options struct {
	Summary  forge.ChangeSummary
	Provider forge.Provider
	OpenURL  func(string) error
	Now      func() time.Time
	Width    int
	Height   int
	Dark     bool
	// Answers stores the agent's inline answers. Optional.
	Answers *state.Answers
}

// Model is the detail view.
type Model struct {
	opts Options
	// seq identifies this view instance so results for a view the user has
	// already left are ignored.
	seq uint64

	change     *forge.Change
	changeErr  error
	checks     []forge.Check
	checksErr  error
	loading    bool
	checksBusy bool
	allChecks  bool // list every check, not just failures

	// The conversation (nil provider support: commentsOff) and the inline
	// threads, loaded with the change.
	comments     []forge.Comment
	commentsErr  error
	commentsBusy bool
	commentsOff  bool
	threads      []forge.Thread
	threadsErr   error
	threadsBusy  bool
	answers      []state.Answer

	width, height int
	dark          bool
	offset        int
	lines         []string
	// commentsAt is the line where the comments start (for m).
	commentsAt int
	status     string
}

var nextSeq atomic.Uint64

type changeMsg struct {
	seq    uint64
	change *forge.Change
	err    error
}

type checksMsg struct {
	seq    uint64
	checks []forge.Check
	err    error
}

type openedMsg struct{ err error }

type commentsMsg struct {
	seq      uint64
	comments []forge.Comment
	err      error
}

type threadsMsg struct {
	seq     uint64
	threads []forge.Thread
	err     error
}

// New creates the view. Call Init to start loading.
func New(opts Options) Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := Model{opts: opts, seq: nextSeq.Add(1), width: max(opts.Width, 20), height: max(opts.Height, 5), dark: opts.Dark}
	m.loading = true
	if opts.Answers != nil {
		m.answers = opts.Answers.Load(opts.Summary.Ref)
	}
	m.rebuild()
	return m
}

// Init starts loading the change.
func (m Model) Init() tea.Cmd { return m.loadChange() }

func (m Model) loadChange() tea.Cmd {
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		c, err := p.GetChange(context.Background(), ref)
		return changeMsg{seq, c, err}
	}
}

// loadComments starts loading the conversation and the inline threads.
func (m *Model) loadComments() tea.Cmd {
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	m.threadsBusy = true
	cmds := []tea.Cmd{func() tea.Msg {
		ts, err := p.ListThreads(context.Background(), ref)
		return threadsMsg{seq, ts, err}
	}}
	if cl, ok := p.(forge.CommentLister); ok {
		m.commentsBusy = true
		cmds = append(cmds, func() tea.Msg {
			cs, err := cl.ListComments(context.Background(), ref)
			return commentsMsg{seq, cs, err}
		})
	} else {
		m.commentsOff = true
	}
	return tea.Batch(cmds...)
}

func (m Model) loadChecks(headSHA string) tea.Cmd {
	p, ref, seq := m.opts.Provider, m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		cs, err := p.GetChecks(context.Background(), ref, headSHA)
		return checksMsg{seq, cs, err}
	}
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.rebuild()

	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.rebuild()

	case changeMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		m.change, m.changeErr = msg.change, msg.err
		var cmds []tea.Cmd
		if msg.err == nil {
			if msg.change.HeadSHA != "" {
				m.checksBusy = true
				cmds = append(cmds, m.loadChecks(msg.change.HeadSHA))
			}
			cmds = append(cmds, m.loadComments())
		}
		m.rebuild()
		return m, tea.Batch(cmds...)

	case commentsMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.commentsBusy = false
		m.comments, m.commentsErr = msg.comments, msg.err
		m.rebuild()

	case threadsMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.threadsBusy = false
		m.threads, m.threadsErr = msg.threads, msg.err
		m.rebuild()

	case checksMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.checksBusy = false
		m.checks, m.checksErr = msg.checks, msg.err
		m.rebuild()

	case agent.AnswersChanged:
		if msg.Ref == m.opts.Summary.Ref && m.opts.Answers != nil {
			m.answers = m.opts.Answers.Load(msg.Ref)
			m.rebuild()
		}

	case openedMsg:
		if msg.err != nil {
			m.status = msg.err.Error()
		}

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc", "h", "left", "backspace":
		return m, func() tea.Msg { return BackMsg{} }
	case "j", "down":
		m.scroll(1)
	case "k", "up":
		m.scroll(-1)
	case "ctrl+d", "pgdown", "space":
		m.scroll(m.bodyRows() / 2)
	case "ctrl+u", "pgup":
		m.scroll(-m.bodyRows() / 2)
	case "g", "home":
		m.scroll(-len(m.lines))
	case "G", "end":
		m.scroll(len(m.lines))
	case "r":
		if !m.loading {
			m.loading = true
			m.status = ""
			m.rebuild()
			return m, m.loadChange()
		}
	case "o":
		if m.opts.OpenURL != nil {
			open, u := m.opts.OpenURL, m.opts.Summary.URL
			return m, func() tea.Msg { return openedMsg{open(u)} }
		}
	case "a", "A":
		req := agent.Request{Summary: m.opts.Summary, Change: m.change, Interactive: msg.String() == "A"}
		return m, func() tea.Msg { return req }
	case "m":
		m.offset = 0
		m.scroll(m.commentsAt)
	case "c":
		m.allChecks = !m.allChecks
		m.rebuild()
	case "d", "enter", "l", "right":
		s, c := m.opts.Summary, m.change
		return m, func() tea.Msg { return OpenDiffMsg{s, c} }
	}
	return m, nil
}

func (m *Model) scroll(d int) {
	m.offset = max(0, min(m.offset+d, len(m.lines)-m.bodyRows()))
}

const headerRows, footerRows = 2, 2 // title bar + rule; rule + keys

func (m Model) bodyRows() int { return max(1, m.height-headerRows-footerRows) }

var (
	boldStyle     = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Faint(true)
	refStyle      = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	greenStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	redStyle      = lipgloss.NewStyle().Foreground(lipgloss.Red)
	yellowStyle   = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	outdatedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("208")).Bold(true) // orange, as in the inbox
	purpleStyle   = lipgloss.NewStyle().Foreground(lipgloss.Magenta)
	answerStyle   = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan)
	branchStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Cyan)
)

// section is a heading with a rule to the screen's edge.
func (m Model) section(title string) string { return style.Section(title, m.width) }

// rebuild regenerates the scrollable content after data or size changes.
func (m *Model) rebuild() {
	var b []string
	add := func(s ...string) { b = append(b, s...) }
	c := m.change
	commentsIdx := -1 // where the comments start in b

	switch {
	case c == nil && m.loading:
		add(style.Dim("Loading…"))
	case c == nil && m.changeErr != nil:
		add(redStyle.Render("Could not load: "+m.changeErr.Error()), "", style.Dim("r to retry · q to go back"))
	case c != nil:
		add(m.metaLines(c)...)
		add("", m.section("Reviewers"))
		add(m.reviewerLines(c)...)
		add("", m.section("Checks"))
		add(m.checkLines()...)
		add("", m.section("Description"))
		add(m.descriptionLines(c.Body)...)
		commentsIdx = len(b)
		add(m.commentLines()...)
	}

	var lines []string
	commentsAt := 0
	for i, l := range b {
		if i == commentsIdx {
			commentsAt = len(lines)
		}
		lines = append(lines, strings.Split(l, "\n")...)
	}
	m.lines, m.commentsAt = lines, commentsAt
	m.scroll(0)
}

func (m Model) metaLines(c *forge.Change) []string {
	who := "@" + c.Author
	if c.SourceBranch != "" {
		who += fmt.Sprintf(" wants to merge %s → %s", branchStyle.Render(c.SourceBranch), branchStyle.Render(c.TargetBranch))
	}
	meta := []string{who}
	var facts []string
	if !c.CreatedAt.IsZero() {
		facts = append(facts, "opened "+ago(m.opts.Now(), c.CreatedAt))
	}
	if !c.UpdatedAt.IsZero() {
		facts = append(facts, "updated "+ago(m.opts.Now(), c.UpdatedAt))
	}
	if c.ChangedFiles >= 0 {
		f := fmt.Sprintf("%d file", c.ChangedFiles)
		if c.ChangedFiles != 1 {
			f += "s"
		}
		if c.Additions >= 0 {
			f = greenStyle.Render(fmt.Sprintf("+%d", c.Additions)) + " " + redStyle.Render(fmt.Sprintf("−%d", c.Deletions)) + " in " + f
		}
		facts = append(facts, f)
	}
	if len(facts) > 0 {
		meta = append(meta, style.Dim(strings.Join(facts, " · ")))
	}
	if len(c.Labels) > 0 {
		var pills []string
		for _, l := range c.Labels {
			pills = append(pills, style.Pill(l, nil, style.RaisedBG(m.dark)))
		}
		meta = append(meta, strings.Join(pills, " "))
	}
	return meta
}

func reviewIcon(s forge.ReviewState) (string, lipgloss.Style, string) {
	switch s {
	case forge.ReviewApproved:
		return "✓", greenStyle, "approved"
	case forge.ReviewChangesRequested:
		return "✗", redStyle, "changes requested"
	case forge.ReviewCommented:
		return "●", purpleStyle, "commented"
	case forge.ReviewDismissed:
		return "–", dimStyle, "dismissed"
	}
	return "○", yellowStyle, "review pending"
}

func (m Model) reviewerLines(c *forge.Change) []string {
	if len(c.Reviewers) == 0 {
		return []string{style.Dim("  No reviewers")}
	}
	me := m.opts.Provider.Account().Username
	w := 0
	for _, r := range c.Reviewers {
		w = max(w, ansi.StringWidth(r.Name)+1)
	}
	var out []string
	for _, r := range c.Reviewers {
		icon, iconSty, label := reviewIcon(r.State)
		name := "@" + r.Name
		if r.Team {
			name = "team:" + r.Name
		}
		if r.Name == me && !r.Team {
			label += " (you)"
		}
		line := fmt.Sprintf("  %s %s %s", iconSty.Render(icon), fitW(name, min(w+5, 30)), style.Dim(label))
		if r.Outdated {
			line += style.Dim(" · ") + outdatedStyle.Render("↻ new commits since")
		}
		out = append(out, line)
	}
	return out
}

func checkIcon(s forge.CheckStatus) (string, lipgloss.Style) {
	switch s {
	case forge.CheckSuccess:
		return "✓", greenStyle
	case forge.CheckFailure:
		return "✗", redStyle
	case forge.CheckRunning:
		return "◐", yellowStyle
	case forge.CheckPending:
		return "○", yellowStyle
	}
	return "–", dimStyle // cancelled, skipped, neutral
}

// checkSummary renders "11 passed, 2 skipped, 1 failed", omitting
// categories with no checks.
func checkSummary(checks []forge.Check) string {
	n := forge.CheckCounts(checks)
	var parts []string
	for _, p := range []struct {
		s     forge.CheckStatus
		label string
		style lipgloss.Style
	}{
		{forge.CheckSuccess, "passed", greenStyle},
		{forge.CheckSkipped, "skipped", dimStyle},
		{forge.CheckFailure, "failed", redStyle},
		{forge.CheckRunning, "running", yellowStyle},
		{forge.CheckPending, "pending", yellowStyle},
		{forge.CheckCancelled, "cancelled", dimStyle},
		{forge.CheckNeutral, "neutral", dimStyle},
	} {
		if n[p.s] > 0 {
			parts = append(parts, p.style.Render(fmt.Sprintf("%d %s", n[p.s], p.label)))
		}
	}
	return strings.Join(parts, style.Dim(", "))
}

// checkOrder sorts failures first, then in-progress, then the rest.
func checkOrder(s forge.CheckStatus) int {
	switch s {
	case forge.CheckFailure:
		return 0
	case forge.CheckRunning:
		return 1
	case forge.CheckPending:
		return 2
	case forge.CheckSuccess:
		return 3
	}
	return 4
}

func (m Model) checkLines() []string {
	switch {
	case m.checksBusy:
		return []string{style.Dim("  Loading…")}
	case m.checksErr != nil:
		return []string{redStyle.Render("  Could not load checks: " + m.checksErr.Error())}
	case len(m.checks) == 0:
		return []string{style.Dim("  No checks reported")}
	}
	out := []string{"  " + checkSummary(m.checks)}
	// By default only failures are listed; c shows every check.
	var checks []forge.Check
	for _, c := range m.checks {
		if m.allChecks || c.Status == forge.CheckFailure {
			checks = append(checks, c)
		}
	}
	slices.SortStableFunc(checks, func(a, b forge.Check) int {
		return cmp.Or(cmp.Compare(checkOrder(a.Status), checkOrder(b.Status)), cmp.Compare(a.Name, b.Name))
	})
	nameW := 0
	for _, c := range checks {
		nameW = max(nameW, ansi.StringWidth(c.Name))
	}
	nameW = min(nameW, 40)
	for _, c := range checks {
		icon, iconSty := checkIcon(c.Status)
		line := fmt.Sprintf("  %s %s", iconSty.Render(icon), fitW(c.Name, nameW))
		desc := c.Description
		if c.Optional && c.Status == forge.CheckFailure {
			desc = strings.TrimSpace("allowed to fail · " + desc)
		}
		if desc != "" {
			line += "  " + style.Dim(ansi.Truncate(desc, max(10, m.width-nameW-8), "…"))
		}
		out = append(out, line)
	}
	return out
}

func (m Model) descriptionLines(body string) []string {
	if strings.TrimSpace(body) == "" {
		return []string{style.Dim("  No description provided.")}
	}
	return []string{m.markdown(body, 0)}
}

// commentLines renders the conversation and an overview of the inline
// threads.
func (m Model) commentLines() []string {
	out := m.answerLines()
	if !m.commentsOff {
		title := "Conversation"
		if len(m.comments) > 0 {
			title += fmt.Sprintf(" (%d)", len(m.comments))
		}
		out = append(out, "", m.section(title))
		switch {
		case m.commentsBusy:
			out = append(out, style.Dim("  Loading…"))
		case m.commentsErr != nil:
			out = append(out, redStyle.Render("  Could not load comments: "+m.commentsErr.Error()))
		case len(m.comments) == 0:
			out = append(out, style.Dim("  No comments yet."))
		}
		for i, c := range m.comments {
			if i > 0 {
				out = append(out, "")
			}
			out = append(out, m.commentHeader(c))
			if strings.TrimSpace(c.Body) != "" {
				out = append(out, m.markdown(c.Body, 2))
			}
		}
	}

	unresolved := 0
	for _, t := range m.threads {
		if !t.Resolved {
			unresolved++
		}
	}
	title := "Inline comments"
	if len(m.threads) > 0 {
		title += fmt.Sprintf(" (%d", len(m.threads))
		if unresolved > 0 {
			title += fmt.Sprintf(", %d unresolved", unresolved)
		}
		title += ")"
	}
	out = append(out, "", m.section(title))
	switch {
	case m.threadsBusy:
		return append(out, style.Dim("  Loading…"))
	case m.threadsErr != nil:
		return append(out, redStyle.Render("  Could not load inline comments: "+m.threadsErr.Error()))
	case len(m.threads) == 0:
		return append(out, style.Dim("  None on the diff."))
	}
	for _, t := range m.threads {
		out = append(out, m.threadLine(t))
	}
	return append(out, style.Dim("  d opens the diff, where you can read them in place, reply (r) and resolve (x)"))
}

// answerLines renders the agent's inline conversations, newest last, each
// first answer followed by its follow-ups.
func (m Model) answerLines() []string {
	if len(m.answers) == 0 {
		return nil
	}
	convos := state.Threads(m.answers)
	out := []string{"", m.section(fmt.Sprintf("Agent answers (%d)", len(convos)))}
	for ci, c := range convos {
		if ci > 0 {
			out = append(out, "")
		}
		for _, ai := range c {
			a := m.answers[ai]
			var h string
			if a.Parent == "" {
				h = "  " + answerStyle.Bold(true).Render("🤖 "+a.Agent)
			} else {
				out = append(out, "")
				h = "  " + answerStyle.Render("── follow-up")
			}
			if !a.AskedAt.IsZero() {
				h += style.Dim(" · " + ago(m.opts.Now(), a.AskedAt))
			}
			if a.Focus != "" && a.Parent == "" {
				h += style.Dim(" · " + a.Focus)
			}
			if m.change != nil && a.HeadSHA != "" && a.HeadSHA != m.change.HeadSHA {
				h += style.Dim(" · on an older commit")
			}
			q := a.Question
			if q == "" {
				q = "(explain this)"
			}
			out = append(out, h, "  "+boldStyle.Render("Q: "+q))
			switch {
			case a.Pending:
				out = append(out, answerStyle.Render("  thinking… the answer will appear here"))
			case a.Error != "":
				out = append(out, redStyle.Render("  ⚠ "+a.Error))
			default:
				out = append(out, m.markdown(a.Text, 2))
			}
		}
	}
	return append(out, style.Dim("  In the diff (d), a on an answer follows up and D dismisses it"))
}

func (m Model) commentHeader(c forge.Comment) string {
	h := "  " + boldStyle.Render("@"+c.Author)
	if !c.CreatedAt.IsZero() {
		h += style.Dim(" · " + ago(m.opts.Now(), c.CreatedAt))
	}
	if c.Review != "" {
		icon, sty, label := reviewIcon(c.Review)
		if c.Review == forge.ReviewCommented {
			label = "reviewed"
		}
		h += style.Dim(" · ") + sty.Render(icon+" "+label)
	}
	return h
}

// threadLine is one inline thread: where, who, the start of the first
// comment, and how many replies.
func (m Model) threadLine(t forge.Thread) string {
	loc := t.Path
	if t.Line > 0 {
		loc += fmt.Sprintf(":%d", t.Line)
	}
	var first forge.Comment
	if len(t.Comments) > 0 {
		first = t.Comments[0]
	}
	text, _, _ := strings.Cut(strings.TrimSpace(first.Body), "\n")
	var tags []string
	if n := len(t.Comments) - 1; n == 1 {
		tags = append(tags, "1 reply")
	} else if n > 1 {
		tags = append(tags, fmt.Sprintf("%d replies", n))
	}
	if t.Outdated() {
		tags = append(tags, "outdated")
	}
	icon, iconSty := "●", yellowStyle
	if t.Resolved {
		icon, iconSty = "✓", greenStyle
		tags = append(tags, "resolved")
	}
	line := fmt.Sprintf("  %s %s  %s %s", iconSty.Render(icon), refStyle.Render(loc), boldStyle.Render("@"+first.Author), text)
	if len(tags) > 0 {
		line += style.Dim(" · " + strings.Join(tags, " · "))
	}
	line = ansi.Truncate(line, max(20, m.width), "…")
	if t.Resolved {
		return style.Dim(ansi.Strip(line))
	}
	return line
}

// markdown renders body for the terminal, indented by indent more than
// glamour's own margin. On failure it returns the raw text.
func (m Model) markdown(body string, indent int) string {
	glamourStyle := "light"
	if m.dark {
		glamourStyle = "dark"
	}
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(glamourStyle), glamour.WithWordWrap(max(20, m.width-4-indent)))
	out := body
	if err == nil {
		if rendered, err := r.Render(body); err == nil {
			out = strings.Trim(rendered, "\n")
		}
	}
	if indent == 0 {
		return out
	}
	pad := strings.Repeat(" ", indent)
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}

// View renders the detail view.
func (m Model) View() string {
	s := m.opts.Summary
	title := s.Title
	if m.change != nil {
		title = m.change.Title
	}
	header := style.TitleBar(refStyle.Render(s.Ref.String())+" "+boldStyle.Render(title), m.stateBadge(), m.width)

	rows := m.bodyRows()
	end := min(len(m.lines), m.offset+rows)
	body := m.lines[m.offset:end]

	footer := style.Hints("d files · m comments · a ask agent · A agent session · c checks · o browser · r reload · q back")
	if m.status != "" {
		footer = style.Dim(" " + m.status)
	}
	if len(m.lines) > rows { // the scroll position stays at the right edge
		pct := style.Dim(fmt.Sprintf("%d%% ", 100*end/len(m.lines)))
		footer = ansi.Truncate(footer, max(0, m.width-lipgloss.Width(pct)-1), "…")
		footer += strings.Repeat(" ", max(1, m.width-lipgloss.Width(footer)-lipgloss.Width(pct))) + pct
	}

	var b strings.Builder
	b.WriteString(header + "\n" + style.Rule(m.width) + "\n")
	for _, l := range body {
		b.WriteString(ansi.Truncate(l, m.width, "") + "\n")
	}
	b.WriteString(strings.Repeat("\n", rows-len(body)))
	b.WriteString(style.Rule(m.width) + "\n")
	b.WriteString(ansi.Truncate(footer, m.width, "…"))
	return b.String()
}

func (m Model) stateBadge() string {
	c := m.change
	switch {
	case m.loading && c == nil:
		return style.Dim("loading…")
	case c == nil:
		return ""
	case c.State == forge.StateMerged:
		return style.Pill("merged", lipgloss.Black, lipgloss.Magenta)
	case c.State == forge.StateClosed:
		return style.Pill("closed", lipgloss.Black, lipgloss.Red)
	case c.Draft:
		return style.Pill("draft", nil, style.RaisedBG(m.dark))
	}
	return style.Pill("open", lipgloss.Black, lipgloss.Green)
}

func fitW(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Format("Jan 2, 2006")
}
