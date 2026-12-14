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

	width, height int
	dark          bool
	offset        int
	lines         []string
	status        string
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

// New creates the view. Call Init to start loading.
func New(opts Options) Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := Model{opts: opts, seq: nextSeq.Add(1), width: max(opts.Width, 20), height: max(opts.Height, 5), dark: opts.Dark}
	m.loading = true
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
		var cmd tea.Cmd
		if msg.err == nil && msg.change.HeadSHA != "" {
			m.checksBusy = true
			cmd = m.loadChecks(msg.change.HeadSHA)
		}
		m.rebuild()
		return m, cmd

	case checksMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.checksBusy = false
		m.checks, m.checksErr = msg.checks, msg.err
		m.rebuild()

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
		req := agent.Request{Summary: m.opts.Summary, Change: m.change, Resume: msg.String() == "A"}
		return m, func() tea.Msg { return req }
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

const headerRows, footerRows = 2, 1

func (m Model) bodyRows() int { return max(1, m.height-headerRows-footerRows) }

var (
	boldStyle     = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Faint(true)
	refStyle      = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	sectionStyle  = lipgloss.NewStyle().Bold(true).Underline(true)
	greenStyle    = lipgloss.NewStyle().Foreground(lipgloss.Green)
	redStyle      = lipgloss.NewStyle().Foreground(lipgloss.Red)
	yellowStyle   = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	outdatedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("208")).Bold(true) // orange, as in the inbox
	purpleStyle   = lipgloss.NewStyle().Foreground(lipgloss.Magenta)
	badgeStyle    = lipgloss.NewStyle().Padding(0, 1).Bold(true)
)

// rebuild regenerates the scrollable content after data or size changes.
func (m *Model) rebuild() {
	var b []string
	add := func(s ...string) { b = append(b, s...) }
	c := m.change

	switch {
	case c == nil && m.loading:
		add(style.Dim("Loading…"))
	case c == nil && m.changeErr != nil:
		add(redStyle.Render("Could not load: "+m.changeErr.Error()), "", style.Dim("r to retry · q to go back"))
	case c != nil:
		add(m.metaLines(c)...)
		add("", sectionStyle.Render("Reviewers"))
		add(m.reviewerLines(c)...)
		add("", sectionStyle.Render("Checks"))
		add(m.checkLines()...)
		add("", sectionStyle.Render("Description"))
		add(m.descriptionLines(c.Body)...)
	}

	var lines []string
	for _, l := range b {
		lines = append(lines, strings.Split(l, "\n")...)
	}
	m.lines = lines
	m.scroll(0)
}

func (m Model) metaLines(c *forge.Change) []string {
	who := "@" + c.Author
	if c.SourceBranch != "" {
		who += fmt.Sprintf(" wants to merge %s → %s", boldStyle.Render(c.SourceBranch), boldStyle.Render(c.TargetBranch))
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
		meta = append(meta, "Labels: "+strings.Join(c.Labels, ", "))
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
	glamourStyle := "light"
	if m.dark {
		glamourStyle = "dark"
	}
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(glamourStyle), glamour.WithWordWrap(max(20, m.width-4)))
	if err == nil {
		if out, err := r.Render(body); err == nil {
			return []string{strings.Trim(out, "\n")}
		}
	}
	// Fall back to the raw text if rendering fails.
	return []string{body}
}

// View renders the detail view.
func (m Model) View() string {
	s := m.opts.Summary
	title := s.Title
	if m.change != nil {
		title = m.change.Title
	}
	left := refStyle.Render(s.Ref.String()) + " " + boldStyle.Render(title)
	right := m.stateBadge()
	avail := max(10, m.width-lipgloss.Width(right)-1)
	if lipgloss.Width(left) > avail {
		left = ansi.Truncate(left, avail, "…")
	}
	header := left + strings.Repeat(" ", max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))) + right

	rows := m.bodyRows()
	end := min(len(m.lines), m.offset+rows)
	body := m.lines[m.offset:end]

	footer := "d/enter files changed · a ask agent · A resume · c all checks · q back · j/k scroll · o open in browser · r reload"
	if len(m.lines) > rows {
		footer += fmt.Sprintf(" · %d%%", 100*end/len(m.lines))
	}
	if m.status != "" {
		footer = m.status
	}

	var b strings.Builder
	b.WriteString(header + "\n\n")
	for _, l := range body {
		b.WriteString(ansi.Truncate(l, m.width, "") + "\n")
	}
	b.WriteString(strings.Repeat("\n", rows-len(body)))
	b.WriteString(style.Dim(footer))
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
		return badgeStyle.Foreground(lipgloss.Magenta).Render("merged")
	case c.State == forge.StateClosed:
		return badgeStyle.Foreground(lipgloss.Red).Render("closed")
	case c.Draft:
		return badgeStyle.Faint(true).Render("draft")
	}
	return badgeStyle.Foreground(lipgloss.Green).Render("open")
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
