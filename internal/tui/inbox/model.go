// Package inbox is the TUI view listing changes awaiting the user's review
// across all accounts.
package inbox

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
	"github.com/ajchili/breview/internal/tui/style"
)

// Options configures the inbox model.
type Options struct {
	// Initial is shown immediately (usually the disk cache).
	Initial data.Snapshot
	// Fetch fetches a fresh snapshot from all accounts.
	Fetch func(context.Context) data.Snapshot
	// SaveCache persists a snapshot. Optional.
	SaveCache func(data.Snapshot) error
	// OpenURL opens a change in the browser.
	OpenURL func(string) error
	// Now returns the current time. Optional; defaults to time.Now.
	Now func() time.Time
	// Lookup fetches a change's review status (the user's own review, or
	// for the user's own change (authored) how others reviewed it) and its
	// line counts. Optional; without it neither is shown.
	Lookup func(ctx context.Context, ref forge.ChangeRef, authored bool) (data.Lookup, error)
	// CheckUpdate looks for (and may install) a new breview release and
	// returns a notice to show, or "". Optional.
	CheckUpdate func(context.Context) string
}

// Model is the inbox view.
type Model struct {
	opts       Options
	snap       data.Snapshot
	items      []forge.ChangeSummary
	sort       data.SortMode
	list       data.List
	cursor     int
	offset     int
	width      int
	height     int
	refreshing bool
	status     string
	showHelp   bool
	// showApproved shows review requests the user already approved; they're
	// hidden by default (a toggles).
	showApproved bool
	// notice is the result of the update check.
	notice string

	// Review lookups started by the latest refresh (generation gen).
	gen     int
	loading map[forge.ChangeRef]bool
	failed  map[forge.ChangeRef]bool
	total   int
	// sems caps concurrent lookups per account (shared by model copies).
	sems     map[string]chan struct{}
	spin     int
	spinning bool
}

// lookupsPerAccount caps concurrent review lookups against one account.
const lookupsPerAccount = 6

// OpenMsg asks the parent to show the detail view for a change.
type OpenMsg struct{ Summary forge.ChangeSummary }

type fetchedMsg struct{ snap data.Snapshot }
type openedMsg struct{ err error }
type cacheSavedMsg struct{ err error }
type tickMsg struct{}
type spinMsg struct{}
type updateMsg struct{ notice string }
type lookupMsg struct {
	gen int
	ref forge.ChangeRef
	res data.Lookup
	err error
}

// New creates the model.
func New(opts Options) Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := Model{opts: opts, snap: opts.Initial, width: 80, height: 24, sems: map[string]chan struct{}{}}
	m.items = m.visible(m.list)
	return m
}

// Init starts a refresh on launch and the clock that keeps ages current.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.refreshCmd(), tick()}
	if check := m.opts.CheckUpdate; check != nil {
		cmds = append(cmds, func() tea.Msg { return updateMsg{check(context.Background())} })
	}
	return tea.Batch(cmds...)
}

func tick() tea.Cmd {
	return tea.Tick(time.Minute, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) refreshCmd() tea.Cmd {
	m.refreshing = true
	fetch := m.opts.Fetch
	return func() tea.Msg { return fetchedMsg{fetch(context.Background())} }
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clamp()

	case tickMsg:
		return m, tick()

	case fetchedMsg:
		m.refreshing = false
		selected := m.selectedRef()
		m.snap = data.Merge(m.snap, msg.snap)
		m.setItems(selected)
		if errs := m.snap.Errors(); len(errs) > 0 {
			m.status = fmt.Sprintf("%d account(s) failed to refresh", len(errs))
		} else {
			m.status = ""
		}
		if cmd := m.lookupReviews(msg.snap); cmd != nil {
			return m, cmd // the cache is saved once the lookups finish
		}
		return m, m.saveCmd()

	case lookupMsg:
		if msg.gen != m.gen || !m.loading[msg.ref] {
			return m, nil // from an earlier refresh
		}
		delete(m.loading, msg.ref)
		switch {
		case msg.err != nil:
			m.failed[msg.ref] = true // keep any earlier result
		case msg.res.Review != nil || msg.res.Lines != nil:
			m.snap = m.snap.WithLookup(msg.ref, msg.res)
			m.setItems(m.selectedRef())
		}
		if len(m.loading) == 0 {
			return m, m.saveCmd()
		}

	case updateMsg:
		m.notice = msg.notice
		m.clamp()

	case spinMsg:
		m.spin++
		if len(m.loading) == 0 {
			m.spinning = false
			return m, nil
		}
		return m, spinTick()

	case cacheSavedMsg:
		if msg.err != nil {
			m.status = "could not save cache: " + msg.err.Error()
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

func (m Model) saveCmd() tea.Cmd {
	if m.opts.SaveCache == nil {
		return nil
	}
	snap, save := m.snap, m.opts.SaveCache
	return func() tea.Msg { return cacheSavedMsg{save(snap)} }
}

func spinTick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

// lookupReviews starts a review lookup for every change in the accounts
// that just refreshed successfully.
func (m *Model) lookupReviews(fresh data.Snapshot) tea.Cmd {
	if m.opts.Lookup == nil {
		return nil
	}
	m.gen++
	m.loading, m.failed = map[forge.ChangeRef]bool{}, map[forge.ChangeRef]bool{}
	var cmds []tea.Cmd
	for _, r := range fresh.Results {
		if r.Err != "" {
			continue
		}
		sem, ok := m.sems[r.Account]
		if !ok {
			sem = make(chan struct{}, lookupsPerAccount)
			m.sems[r.Account] = sem
		}
		for _, list := range []struct {
			items    []forge.ChangeSummary
			authored bool
		}{{r.Items, false}, {r.Authored, true}} {
			for _, it := range list.items {
				if m.loading[it.Ref] {
					continue
				}
				m.loading[it.Ref] = true
				gen, ref, lookup, authored := m.gen, it.Ref, m.opts.Lookup, list.authored
				cmds = append(cmds, func() tea.Msg {
					sem <- struct{}{}
					defer func() { <-sem }()
					res, err := lookup(context.Background(), ref, authored)
					return lookupMsg{gen, ref, res, err}
				})
			}
		}
	}
	m.total = len(m.loading)
	if len(cmds) == 0 {
		return nil
	}
	if !m.spinning {
		m.spinning = true
		cmds = append(cmds, spinTick())
	}
	return tea.Batch(cmds...)
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "ctrl+d", "pgdown":
		m.move(m.visibleRows() / 2)
	case "ctrl+u", "pgup":
		m.move(-m.visibleRows() / 2)
	case "g", "home":
		m.move(-len(m.items))
	case "G", "end":
		m.move(len(m.items))
	case "r":
		if !m.refreshing {
			return m, m.refreshCmd()
		}
	case "s":
		selected := m.selectedRef()
		m.sort = m.sort.Next()
		m.setItems(selected)
	case "tab", "shift+tab":
		m.list = 1 - m.list
		m.cursor, m.offset = 0, 0
		m.setItems(nil)
	case "enter", "l", "right":
		if it, ok := m.selected(); ok {
			return m, func() tea.Msg { return OpenMsg{it} }
		}
	case "o":
		if it, ok := m.selected(); ok && m.opts.OpenURL != nil {
			open, u := m.opts.OpenURL, it.URL
			return m, func() tea.Msg { return openedMsg{open(u)} }
		}
	case "a":
		if m.list == data.ListReview {
			selected := m.selectedRef()
			m.showApproved = !m.showApproved
			m.setItems(selected)
		}
	case "?":
		m.showHelp = !m.showHelp
		m.clamp()
	}
	return m, nil
}

func (m *Model) selected() (forge.ChangeSummary, bool) {
	if m.cursor < 0 || m.cursor >= len(m.items) {
		return forge.ChangeSummary{}, false
	}
	return m.items[m.cursor], true
}

func (m *Model) selectedRef() *forge.ChangeRef {
	if it, ok := m.selected(); ok {
		return &it.Ref
	}
	return nil
}

// visible is a list as shown: sorted, and in the review list without the
// changes the user already approved, unless they asked to see them.
func (m Model) visible(list data.List) []forge.ChangeSummary {
	items := m.snap.Items(list, m.sort)
	if list != data.ListReview || m.showApproved {
		return items
	}
	return slices.DeleteFunc(items, approved)
}

// hiddenApproved counts the review requests hidden by visible.
func (m Model) hiddenApproved() int {
	if m.showApproved {
		return 0
	}
	n := 0
	for _, it := range m.snap.Items(data.ListReview, m.sort) {
		if approved(it) {
			n++
		}
	}
	return n
}

// approved reports whether the user's approval of a change still stands:
// commits pushed since (↻) put it back up for review.
func approved(it forge.ChangeSummary) bool {
	return it.MyReview != nil && it.MyReview.State == forge.ReviewApproved && !it.MyReview.Outdated
}

// approvedHint says how to see or hide approved changes, or "".
func (m Model) approvedHint() string {
	switch {
	case m.list != data.ListReview:
		return ""
	case m.showApproved:
		return "a hide approved"
	}
	if n := m.hiddenApproved(); n > 0 {
		return fmt.Sprintf("%d approved hidden · a show", n)
	}
	return ""
}

// setItems re-sorts and keeps the cursor on the same change if it's still there.
func (m *Model) setItems(keep *forge.ChangeRef) {
	m.items = m.visible(m.list)
	if keep != nil {
		for i, it := range m.items {
			if it.Ref == *keep {
				m.cursor = i
				break
			}
		}
	}
	m.clamp()
}

func (m *Model) move(delta int) {
	m.cursor += delta
	m.clamp()
}

func (m *Model) clamp() {
	m.cursor = max(0, min(m.cursor, len(m.items)-1))
	rows := m.visibleRows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	m.offset = max(0, min(m.offset, len(m.items)-rows))
}

func (m Model) footerLines() []string {
	var lines []string
	errs := m.snap.Errors()
	for i, e := range errs {
		if i == 3 {
			lines = append(lines, fmt.Sprintf("… and %d more", len(errs)-3))
			break
		}
		lines = append(lines, errStyle.Render("✗ "+ansi.Truncate(e, max(m.width-2, 10), "…")))
	}
	if m.notice != "" {
		lines = append(lines, noticeStyle.Render("⬆ "+ansi.Truncate(m.notice, max(m.width-2, 10), "…")))
	}
	if m.status != "" && len(errs) == 0 {
		lines = append(lines, style.Dim(m.status))
	}
	if m.showHelp {
		lines = append(lines,
			style.Dim("j/k ↓/↑ move · g/G top/bottom · ctrl+d/u half page"),
			style.Dim("enter open · o open in browser · r refresh · s cycle sort · tab review requests / mine · a show/hide approved · q quit"),
			reviewLegend(m.list),
		)
	} else {
		keys := "enter open · tab review requests / mine · r refresh · s sort · ? help · q quit"
		if h := m.approvedHint(); h != "" {
			keys = h + " · " + keys
		}
		lines = append(lines, style.Dim(keys))
	}
	return lines
}

func (m Model) visibleRows() int {
	const headerLines = 2
	return max(1, m.height-headerLines-len(m.footerLines()))
}

var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Red)
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	refStyle      = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	accountStyle  = lipgloss.NewStyle().Foreground(lipgloss.Magenta)
	// Review marks: bold, each its own color, so they read at a glance.
	approvedStyle  = lipgloss.NewStyle().Foreground(lipgloss.BrightGreen).Bold(true)
	changesStyle   = lipgloss.NewStyle().Foreground(lipgloss.BrightRed).Bold(true)
	commentedStyle = lipgloss.NewStyle().Foreground(lipgloss.BrightBlue).Bold(true)
	pendingStyle   = lipgloss.NewStyle().Foreground(lipgloss.BrightYellow).Bold(true)
	dismissedStyle = lipgloss.NewStyle().Foreground(lipgloss.BrightBlack).Bold(true)
	outdatedStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("208")).Bold(true) // orange
	tabStyle       = lipgloss.NewStyle().Bold(true).Underline(true)
	noticeStyle    = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan).Bold(true)
	loadingStyle   = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan).Bold(true)
	failedStyle    = lipgloss.NewStyle().Foreground(lipgloss.BrightMagenta).Bold(true)
	addStyle       = lipgloss.NewStyle().Foreground(lipgloss.Green)
	delStyle       = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

// View renders the inbox.
func (m Model) View() tea.View {
	var b strings.Builder

	left := titleStyle.Render("breview") + " · " + m.tabs()
	var right string
	switch fetched := m.snap.OldestFetch(); {
	case m.refreshing:
		right = "refreshing…"
	case len(m.loading) > 0:
		right = fmt.Sprintf("checking reviews %d/%d…", m.total-len(m.loading), m.total)
	case fetched.IsZero():
		right = "not fetched"
	default:
		right = "updated " + age(m.opts.Now().Sub(fetched)) + " ago"
	}
	right = style.Dim(right + " · sort: " + m.sort.String())
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	b.WriteString(left + strings.Repeat(" ", gap) + right + "\n\n")

	rows := m.visibleRows()
	switch {
	case len(m.items) == 0 && m.refreshing:
		b.WriteString(style.Dim("Loading…") + "\n")
		rows--
	case len(m.items) == 0:
		if m.list == data.ListMine {
			b.WriteString("You have no open pull/merge requests.\n")
		} else {
			b.WriteString("Nothing is waiting for your review.")
			if n := m.hiddenApproved(); n > 0 {
				b.WriteString(style.Dim(fmt.Sprintf(" (%d you approved hidden · a to show)", n)))
			}
			b.WriteString("\n")
		}
		rows--
	default:
		end := min(len(m.items), m.offset+rows)
		lines := m.renderRows(m.items[m.offset:end], m.cursor-m.offset)
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
		rows -= len(lines)
	}
	b.WriteString(strings.Repeat("\n", max(0, rows)))
	b.WriteString(strings.Join(m.footerLines(), "\n"))

	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

func (m Model) renderRows(items []forge.ChangeSummary, selected int) []string {
	// Column widths sized to content, capped so the title keeps most space.
	refW, authorW, acctW, addW, delW := 0, 0, 0, 0, 0
	for _, it := range m.items {
		refW = max(refW, ansi.StringWidth(it.Ref.String()))
		authorW = max(authorW, ansi.StringWidth(it.Author)+1)
		acctW = max(acctW, ansi.StringWidth(it.Ref.Account))
		if it.Lines != nil {
			addW = max(addW, ansi.StringWidth(addText(it.Lines)))
			delW = max(delW, ansi.StringWidth(delText(it.Lines)))
		}
	}
	refW, authorW, acctW = min(refW, 40), min(authorW, 16), min(acctW, 14)
	linesW := 0 // "+12 −3", aligned; the column is left out if no sizes are known
	if addW > 0 {
		linesW = addW + 1 + delW
	}
	const markW, ageW, gaps = 2, 4, 5
	titleW := max(10, m.width-2-refW-markW-authorW-acctW-ageW-gaps)
	if linesW > 0 {
		titleW = max(10, titleW-linesW-1)
	}

	now := m.opts.Now()
	out := make([]string, 0, len(items))
	for i, it := range items {
		title := it.Title
		if it.Draft {
			title = "[draft] " + title
		}
		mark := m.reviewMark(it)
		cells := []string{
			fit(it.Ref.String(), refW),
			mark.text(),
			fit(title, titleW),
			fit("@"+it.Author, authorW),
			fit(age(now.Sub(it.UpdatedAt)), ageW),
			fit(it.Ref.Account, acctW),
		}
		if i == selected {
			// The mark keeps its color; reversing it would hide it.
			rest := slices.Clone(cells[2:])
			if linesW > 0 {
				rest = slices.Insert(rest, 1, ansi.Strip(linesCell(it.Lines, addW, delW)))
			}
			out = append(out, selectedStyle.Render("› "+cells[0])+" "+mark.render()+
				selectedStyle.Render(" "+strings.Join(rest, " ")))
			continue
		}
		cells[0] = refStyle.Render(cells[0])
		cells[1] = mark.render()
		if it.Draft {
			cells[2] = style.Dim(cells[2])
		}
		cells[3] = style.Dim(cells[3])
		cells[4] = style.Dim(cells[4])
		cells[5] = accountStyle.Render(cells[5])
		if linesW > 0 {
			cells = slices.Insert(cells, 3, linesCell(it.Lines, addW, delW))
		}
		out = append(out, "  "+strings.Join(cells, " "))
	}
	return out
}

// tabs renders the two lists' names and sizes, the shown one highlighted.
func (m Model) tabs() string {
	review := fmt.Sprintf("Review requested (%d)", len(m.visible(data.ListReview)))
	mine := fmt.Sprintf("Mine (%d)", len(m.visible(data.ListMine)))
	if m.list == data.ListMine {
		return style.Dim(review) + "  " + tabStyle.Render(mine)
	}
	return tabStyle.Render(review) + "  " + style.Dim(mine)
}

// reviewLegend explains the review marks, each in its own color.
func reviewLegend(list data.List) string {
	who := "you: "
	if list == data.ListMine {
		who = "reviewers: "
	}
	parts := []string{
		pendingStyle.Render("○") + style.Dim(" not reviewed"),
		approvedStyle.Render("✓") + style.Dim(" approved"),
		changesStyle.Render("✗") + style.Dim(" changes requested"),
		commentedStyle.Render("●") + style.Dim(" commented"),
		dismissedStyle.Render("–") + style.Dim(" dismissed"),
		outdatedStyle.Render("↻") + style.Dim(" new commits since"),
		loadingStyle.Render(spinnerFrames[0]) + style.Dim(" checking"),
		failedStyle.Render("?") + style.Dim(" check failed"),
	}
	return style.Dim(who) + strings.Join(parts, style.Dim(" · "))
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// mark is the two-cell review status before a title: the user's verdict,
// then ↻ if commits were pushed after it.
type mark struct {
	glyph    string
	paint    func(string) string
	outdated bool
}

func (k mark) text() string {
	if k.outdated {
		return k.glyph + "↻"
	}
	return k.glyph + " "
}

func (k mark) render() string {
	if k.outdated {
		return k.paint(k.glyph) + outdatedStyle.Render("↻")
	}
	return k.paint(k.glyph) + " "
}

func paint(st lipgloss.Style) func(string) string {
	return func(s string) string { return st.Render(s) }
}

func (m Model) reviewMark(it forge.ChangeSummary) mark {
	switch {
	case m.loading[it.Ref]:
		return mark{glyph: spinnerFrames[m.spin%len(spinnerFrames)], paint: paint(loadingStyle)}
	case it.MyReview == nil && m.failed[it.Ref]:
		return mark{glyph: "?", paint: paint(failedStyle)}
	case it.MyReview == nil:
		return mark{glyph: " ", paint: func(s string) string { return s }}
	}
	k := mark{outdated: it.MyReview.Outdated}
	switch it.MyReview.State {
	case forge.ReviewApproved:
		k.glyph, k.paint = "✓", paint(approvedStyle)
	case forge.ReviewChangesRequested:
		k.glyph, k.paint = "✗", paint(changesStyle)
	case forge.ReviewCommented:
		k.glyph, k.paint = "●", paint(commentedStyle)
	case forge.ReviewDismissed:
		k.glyph, k.paint = "–", paint(dismissedStyle)
	default:
		k.glyph, k.paint = "○", paint(pendingStyle)
	}
	return k
}

func addText(l *forge.LineStats) string { return fmt.Sprintf("+%d", l.Additions) }
func delText(l *forge.LineStats) string { return fmt.Sprintf("−%d", l.Deletions) }

// linesCell renders a change's size as "+12 −3": additions right-aligned
// in addW cells, deletions left-aligned in delW, so the columns line up.
// Unknown sizes are blank.
func linesCell(l *forge.LineStats, addW, delW int) string {
	if l == nil {
		return strings.Repeat(" ", addW+1+delW)
	}
	add, del := addText(l), delText(l)
	add = strings.Repeat(" ", max(0, addW-ansi.StringWidth(add))) + add
	del += strings.Repeat(" ", max(0, delW-ansi.StringWidth(del)))
	return addStyle.Render(add) + " " + delStyle.Render(del)
}

// fit truncates or pads s to exactly w cells.
func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// age renders a compact duration: 45s, 12m, 3h, 5d, 2w, 4mo, 1y.
func age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dw", int(d.Hours()/24/7))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
	}
	return fmt.Sprintf("%dy", int(d.Hours()/24/365))
}
