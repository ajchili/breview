// Package tui is the root Bubble Tea model. It routes between the inbox, the
// detail view and the diff view (a stack: inbox → detail → diff).
package tui

import (
	"context"
	"os/exec"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui/detail"
	"github.com/ajchili/breview/internal/tui/diffview"
	"github.com/ajchili/breview/internal/tui/inbox"
)

// Options configures the app.
type Options struct {
	Inbox inbox.Options
	// Providers by account name, used to load change details.
	Providers map[string]forge.Provider
	// CollapsePatterns returns the collapse globs for a repo
	// ("<host>/<repo>"). Optional; nil collapses nothing.
	CollapsePatterns func(repoKey string) []string
	// Viewed stores files marked viewed. Optional.
	Viewed *state.Viewed
	// Local computes diffs with git when a forge's API can't. Optional.
	Local diffview.LocalDiffer
	// Drafts stores pending reviews. Optional; nil disables commenting.
	Drafts *state.Drafts
	// Theme is config.ThemeAuto (follow the terminal), ThemeDark or
	// ThemeLight.
	Theme string
	// Syntax names a Chroma style for code; empty means GitHub's.
	Syntax string
	// Agent is the configured coding agent (empty: claude or opencode
	// from PATH).
	Agent config.Agent
	// Worktree checks a change out for the agent. Optional; nil disables
	// asking an agent.
	Worktree func(context.Context, forge.ChangeRef, forge.CloneSource) (string, error)
	// Answers stores the agent's inline answers. Optional; nil makes `a`
	// open the agent in the terminal instead.
	Answers *state.Answers
	// LookPath, ExecProcess and RunHeadless are for tests; nil uses
	// exec.LookPath, tea.ExecProcess and running the command.
	LookPath    func(string) (string, error)
	ExecProcess func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	RunHeadless func(context.Context, *exec.Cmd) (string, error)
}

// Model is the root model.
type Model struct {
	opts   Options
	inbox  inbox.Model
	detail *detail.Model
	diff   *diffview.Model
	width  int
	height int
	dark   bool
	// split is the diff layout last chosen.
	split bool
	// wrap is whether the diff view last wrapped long lines.
	wrap bool
	// profile is the terminal's color support, reported at startup.
	profile colorprofile.Profile

	// ask is the open "ask an agent" prompt; banner a one-line message
	// over the bottom of the view (busy: checking a change out).
	ask       *asking
	banner    string
	bannerErr bool
	busy      bool
}

// New creates the app.
func New(opts Options) Model {
	dark := opts.Theme != config.ThemeLight
	opts.Inbox.Dark = dark
	return Model{opts: opts, inbox: inbox.New(opts.Inbox), width: 80, height: 24, dark: dark}
}

// Run starts the program on the terminal.
func Run(opts Options) error {
	_, err := tea.NewProgram(New(opts)).Run()
	return err
}

// Init starts the inbox and asks the terminal for its background color so
// markdown renders legibly on light and dark themes.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.inbox.Init(), tea.RequestBackgroundColor)
}

// Update routes messages. Keys go to the active view; everything else goes to
// both views, which ignore messages that aren't theirs (async results for the
// inbox keep arriving while a detail view is open).
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.ask != nil {
			return m.updateAsk(msg)
		}
		if !m.busy {
			m.banner = "" // a key dismisses the message
		}
		switch {
		case m.diff != nil:
			d, cmd := m.diff.Update(msg)
			m.diff = &d
			return m, cmd
		case m.detail != nil:
			d, cmd := m.detail.Update(msg)
			m.detail = &d
			return m, cmd
		}
		return m.updateInbox(msg)

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
	case tea.BackgroundColorMsg:
		if m.forcedTheme() {
			return m, nil // keep the configured theme; views never see it
		}
		m.dark = msg.IsDark()
		m.inbox = m.inbox.SetDark(m.dark)

	case inbox.OpenMsg:
		p, ok := m.opts.Providers[msg.Summary.Ref.Account]
		if !ok {
			return m, nil
		}
		d := detail.New(detail.Options{
			Summary:  msg.Summary,
			Provider: p,
			OpenURL:  m.opts.Inbox.OpenURL,
			Now:      m.opts.Inbox.Now,
			Width:    m.width,
			Height:   m.height,
			Dark:     m.dark,
			Answers:  m.opts.Answers,
		})
		m.detail = &d
		return m, d.Init()

	case agent.Request:
		if m.busy {
			return m, nil
		}
		cmd := m.startAsk(msg)
		return m, cmd
	case agentReadyMsg:
		cmd := m.runAgent(msg)
		return m, cmd
	case agentDoneMsg:
		m.agentDone(msg)
		return m, nil
	case answerDoneMsg:
		cmd := m.answerDone(msg)
		return m, cmd

	case detail.BackMsg:
		m.detail = nil
		return m, nil

	case detail.OpenDiffMsg:
		p, ok := m.opts.Providers[msg.Summary.Ref.Account]
		if !ok {
			return m, nil
		}
		var patterns []string
		if m.opts.CollapsePatterns != nil {
			patterns = m.opts.CollapsePatterns(msg.Summary.Ref.RepoKey())
		}
		d := diffview.New(diffview.Options{
			Summary:  msg.Summary,
			Change:   msg.Change,
			Provider: p,
			Collapse: patterns,
			OpenURL:  m.opts.Inbox.OpenURL,
			Width:    m.width,
			Height:   m.height,
			Dark:     m.dark,
			Profile:  m.profile,
			Syntax:   m.opts.Syntax,
			Split:    m.split,
			Wrap:     m.wrap,
			Now:      m.opts.Inbox.Now,
			Viewed:   m.opts.Viewed,
			Local:    m.opts.Local,
			Drafts:   m.opts.Drafts,
			Answers:  m.opts.Answers,
		})
		m.diff = &d
		return m, d.Init()

	case diffview.BackMsg:
		if m.diff != nil {
			m.split = m.diff.Split() // remember the layout for the next diff
			m.wrap = m.diff.Wrap()
		}
		m.diff = nil
		return m, nil
	}

	var cmds []tea.Cmd
	if m.diff != nil {
		d, cmd := m.diff.Update(msg)
		m.diff = &d
		cmds = append(cmds, cmd)
	}
	if m.detail != nil {
		d, cmd := m.detail.Update(msg)
		m.detail = &d
		cmds = append(cmds, cmd)
	}
	m2, cmd := m.updateInbox(msg)
	return m2, tea.Batch(append(cmds, cmd)...)
}

func (m Model) updateInbox(msg tea.Msg) (Model, tea.Cmd) {
	im, cmd := m.inbox.Update(msg)
	m.inbox = im.(inbox.Model)
	return m, cmd
}

// View renders the active view.
func (m Model) View() tea.View {
	var v tea.View
	switch {
	case m.diff != nil:
		v = tea.NewView(m.diff.View())
	case m.detail != nil:
		v = tea.NewView(m.detail.View())
	default:
		v = m.inbox.View()
	}
	v.Content = m.overlayBottom(v.Content)
	v.AltScreen = true
	return v
}

// forcedTheme reports whether the config pins dark or light.
func (m Model) forcedTheme() bool {
	return m.opts.Theme == config.ThemeDark || m.opts.Theme == config.ThemeLight
}
