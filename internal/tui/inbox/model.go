// Package inbox is the TUI view listing changes awaiting the user's review
// across all accounts.
package inbox

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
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
}

// Model is the inbox view.
type Model struct {
	opts       Options
	snap       data.Snapshot
	items      []forge.ChangeSummary
	sort       data.SortMode
	cursor     int
	offset     int
	width      int
	height     int
	refreshing bool
	status     string
	showHelp   bool
}

// OpenMsg asks the parent to show the detail view for a change.
type OpenMsg struct{ Summary forge.ChangeSummary }

type fetchedMsg struct{ snap data.Snapshot }
type openedMsg struct{ err error }
type cacheSavedMsg struct{ err error }
type tickMsg struct{}

// New creates the model.
func New(opts Options) Model {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := Model{opts: opts, snap: opts.Initial, width: 80, height: 24}
	m.items = m.snap.Items(m.sort)
	return m
}

// Init starts a refresh on launch and the clock that keeps ages current.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.refreshCmd(), tick())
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
		if m.opts.SaveCache != nil {
			snap, save := m.snap, m.opts.SaveCache
			return m, func() tea.Msg { return cacheSavedMsg{save(snap)} }
		}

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
	case "enter", "l", "right":
		if it, ok := m.selected(); ok {
			return m, func() tea.Msg { return OpenMsg{it} }
		}
	case "o":
		if it, ok := m.selected(); ok && m.opts.OpenURL != nil {
			open, u := m.opts.OpenURL, it.URL
			return m, func() tea.Msg { return openedMsg{open(u)} }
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

// setItems re-sorts and keeps the cursor on the same change if it's still there.
func (m *Model) setItems(keep *forge.ChangeRef) {
	m.items = m.snap.Items(m.sort)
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
	if m.status != "" && len(errs) == 0 {
		lines = append(lines, dimStyle.Render(m.status))
	}
	if m.showHelp {
		lines = append(lines,
			dimStyle.Render("j/k ↓/↑ move · g/G top/bottom · ctrl+d/u half page"),
			dimStyle.Render("enter open · o open in browser · r refresh · s cycle sort · q quit"),
		)
	} else {
		lines = append(lines, dimStyle.Render("enter open · r refresh · s sort · ? help · q quit"))
	}
	return lines
}

func (m Model) visibleRows() int {
	const headerLines = 2
	return max(1, m.height-headerLines-len(m.footerLines()))
}

var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	dimStyle      = lipgloss.NewStyle().Faint(true)
	errStyle      = lipgloss.NewStyle().Foreground(lipgloss.Red)
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	refStyle      = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	accountStyle  = lipgloss.NewStyle().Foreground(lipgloss.Magenta)
)

// View renders the inbox.
func (m Model) View() tea.View {
	var b strings.Builder

	left := titleStyle.Render("breview") + fmt.Sprintf(" · Review requested (%d)", len(m.items))
	var right string
	switch fetched := m.snap.OldestFetch(); {
	case m.refreshing:
		right = "refreshing…"
	case fetched.IsZero():
		right = "not fetched"
	default:
		right = "updated " + age(m.opts.Now().Sub(fetched)) + " ago"
	}
	right = dimStyle.Render(right + " · sort: " + m.sort.String())
	gap := max(1, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	b.WriteString(left + strings.Repeat(" ", gap) + right + "\n\n")

	rows := m.visibleRows()
	switch {
	case len(m.items) == 0 && m.refreshing:
		b.WriteString(dimStyle.Render("Loading review requests…") + "\n")
		rows--
	case len(m.items) == 0:
		b.WriteString("Nothing is waiting for your review.\n")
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
	refW, authorW, acctW := 0, 0, 0
	for _, it := range m.items {
		refW = max(refW, ansi.StringWidth(it.Ref.String()))
		authorW = max(authorW, ansi.StringWidth(it.Author)+1)
		acctW = max(acctW, ansi.StringWidth(it.Ref.Account))
	}
	refW, authorW, acctW = min(refW, 40), min(authorW, 16), min(acctW, 14)
	const ageW, gaps = 4, 4
	titleW := max(10, m.width-2-refW-authorW-acctW-ageW-gaps)

	now := m.opts.Now()
	out := make([]string, 0, len(items))
	for i, it := range items {
		title := it.Title
		if it.Draft {
			title = "[draft] " + title
		}
		cells := []string{
			fit(it.Ref.String(), refW),
			fit(title, titleW),
			fit("@"+it.Author, authorW),
			fit(age(now.Sub(it.UpdatedAt)), ageW),
			fit(it.Ref.Account, acctW),
		}
		if i == selected {
			out = append(out, selectedStyle.Render("› "+strings.Join(cells, " ")))
			continue
		}
		cells[0] = refStyle.Render(cells[0])
		if it.Draft {
			cells[1] = dimStyle.Render(cells[1])
		}
		cells[2] = dimStyle.Render(cells[2])
		cells[3] = dimStyle.Render(cells[3])
		cells[4] = accountStyle.Render(cells[4])
		out = append(out, "  "+strings.Join(cells, " "))
	}
	return out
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
