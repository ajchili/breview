package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/localdiff"
)

// Asking an agent: a view sends agent.Request; the app asks for the
// question on the bottom line, checks the change out with git, then hands
// the terminal to the agent until it exits.

// asking is the open question prompt.
type asking struct {
	req   agent.Request
	agent agent.Agent
	input textinput.Model
}

type agentReadyMsg struct {
	cmd *exec.Cmd
	err error
}

type agentDoneMsg struct {
	name string
	err  error
}

var (
	bannerStyle = lipgloss.NewStyle().Foreground(lipgloss.BrightCyan).Bold(true)
	bannerErr   = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

func (m *Model) startAsk(req agent.Request) tea.Cmd {
	if m.opts.Worktree == nil {
		m.setBanner("Asking an agent needs git on your PATH", true)
		return nil
	}
	ag, err := agent.Resolve(m.opts.Agent, m.opts.LookPath)
	if err != nil {
		m.setBanner(err.Error(), true)
		return nil
	}
	if req.Resume {
		if !ag.CanResume() {
			m.setBanner("breview can't resume "+ag.Name+" conversations; press a to ask", true)
			return nil
		}
		return m.prepareAgent(req, ag, "")
	}
	in := textinput.New()
	in.Prompt = "Ask " + ag.Name + " about " + req.Summary.Ref.String() + ": "
	in.Placeholder = "your question (enter alone: summarize the change)"
	in.SetWidth(max(20, m.width-ansi.StringWidth(in.Prompt)-1))
	m.ask = &asking{req: req, agent: ag, input: in}
	return m.ask.input.Focus()
}

func (m Model) updateAsk(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.ask = nil
		return m, nil
	case "enter":
		a := m.ask
		m.ask = nil
		return m, m.prepareAgent(a.req, a.agent, a.input.Value())
	}
	var cmd tea.Cmd
	m.ask.input, cmd = m.ask.input.Update(msg)
	return m, cmd
}

// prepareAgent checks out the change and builds the agent's command.
func (m *Model) prepareAgent(req agent.Request, ag agent.Agent, question string) tea.Cmd {
	p, ok := m.opts.Providers[req.Summary.Ref.Account]
	if !ok {
		m.setBanner("No provider for account "+req.Summary.Ref.Account, true)
		return nil
	}
	cl, ok := p.(forge.Cloner)
	if !ok {
		m.setBanner("Can't check out changes from this forge", true)
		return nil
	}
	m.setBanner("Checking out "+req.Summary.Ref.String()+" for "+ag.Name+"…", false)
	m.busy = true
	worktree := m.opts.Worktree
	return func() tea.Msg {
		ctx := context.Background()
		ref := req.Summary.Ref
		change := req.Change
		if change == nil {
			c, err := p.GetChange(ctx, ref)
			if err != nil {
				return agentReadyMsg{err: err}
			}
			change = c
		}
		src, err := cl.CloneSource(ctx, ref)
		if err != nil {
			return agentReadyMsg{err: err}
		}
		if src.HeadSHA == "" {
			src.HeadSHA = change.HeadSHA
		}
		dir, err := worktree(ctx, ref, src)
		if err != nil {
			return agentReadyMsg{err: err}
		}
		prompt := agent.Prompt(change, localdiff.BaseRef(ref), req.Focus, question)
		cmd, err := ag.Command(dir, prompt, req.Resume)
		return agentReadyMsg{cmd: cmd, err: err}
	}
}

func (m *Model) runAgent(msg agentReadyMsg) tea.Cmd {
	m.busy = false
	if msg.err != nil {
		m.setBanner("Couldn't start the agent: "+msg.err.Error(), true)
		return nil
	}
	m.setBanner("", false)
	run := m.opts.ExecProcess
	if run == nil {
		run = tea.ExecProcess
	}
	name := strings.TrimSuffix(filepath.Base(msg.cmd.Args[0]), ".exe")
	return run(msg.cmd, func(err error) tea.Msg { return agentDoneMsg{name: name, err: err} })
}

func (m *Model) agentDone(msg agentDoneMsg) {
	var ee *exec.ExitError
	switch {
	case msg.err == nil:
		m.setBanner("", false)
	case errors.As(msg.err, &ee):
		m.setBanner(fmt.Sprintf("%s exited with status %d", msg.name, ee.ExitCode()), true)
	default:
		m.setBanner("Couldn't run "+msg.name+": "+msg.err.Error(), true)
	}
}

func (m *Model) setBanner(s string, isErr bool) {
	m.banner, m.bannerErr = s, isErr
}

// overlayBottom replaces the view's last line with the question prompt or
// the banner, if any.
func (m Model) overlayBottom(view string) string {
	var line string
	switch {
	case m.ask != nil:
		line = m.ask.input.View()
	case m.banner != "" && m.bannerErr:
		line = bannerErr.Render(ansi.Truncate(m.banner, max(m.width, 10), "…"))
	case m.banner != "":
		line = bannerStyle.Render(ansi.Truncate(m.banner, max(m.width, 10), "…"))
	default:
		return view
	}
	view = strings.TrimSuffix(view, "\n")
	if i := strings.LastIndex(view, "\n"); i >= 0 {
		return view[:i+1] + line
	}
	return line
}
