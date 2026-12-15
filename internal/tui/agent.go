package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/localdiff"
	"github.com/ajchili/breview/internal/state"
)

// Asking an agent. A view sends agent.Request; the app asks for the
// question on the bottom line, then either
//   - inline (a): runs the agent headless in the background, in a checkout
//     of the change, and stores its reply in Options.Answers, where the
//     views show it next to the code; or
//   - interactive (A): hands the terminal to the agent until it exits,
//     continuing the inline conversation if there is one.

// asking is the open question prompt.
type asking struct {
	req    agent.Request
	agent  agent.Agent
	inline bool
	input  textinput.Model
}

type agentReadyMsg struct {
	cmd *exec.Cmd
	err error
}

type agentDoneMsg struct {
	name string
	err  error
}

type answerDoneMsg struct {
	ref  forge.ChangeRef
	id   string
	text string
	head string
	err  error
}

// answerTimeout bounds one inline answer.
const answerTimeout = 10 * time.Minute

// maxAnswer caps the stored reply.
const maxAnswer = 256 << 10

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
	ref := req.Summary.Ref
	if req.Interactive {
		// Continue the inline conversation when there is one.
		cont := ag.CanResume() && m.hasConversation(ref, ag.Name)
		return m.prepareAgent(req, ag, "", cont)
	}
	inline := ag.CanAnswerInline() && m.opts.Answers != nil
	if inline && m.answering(ref) {
		m.setBanner(ag.Name+" is still answering your last question on "+ref.String(), true)
		return nil
	}
	in := textinput.New()
	about := ref.String()
	if req.Focus != "" {
		about = req.Focus
	}
	in.Prompt = "Ask " + ag.Name + " about " + about + ": "
	in.Placeholder = "your question (enter alone: explain it)"
	if req.Thread != "" && inline {
		in.Prompt = "Follow up with " + ag.Name + ": "
		in.Placeholder = "your follow-up question"
	}
	in.SetWidth(max(20, m.width-ansi.StringWidth(in.Prompt)-1))
	m.ask = &asking{req: req, agent: ag, inline: inline, input: in}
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
		if a.inline {
			return m, m.askInline(a.req, a.agent, a.input.Value())
		}
		return m, m.prepareAgent(a.req, a.agent, a.input.Value(), false)
	}
	var cmd tea.Cmd
	m.ask.input, cmd = m.ask.input.Update(msg)
	return m, cmd
}

// hasConversation reports whether the agent has answered about ref before
// (so its session can be continued).
func (m Model) hasConversation(ref forge.ChangeRef, name string) bool {
	if m.opts.Answers == nil {
		return false
	}
	for _, a := range m.opts.Answers.Load(ref) {
		if a.Agent == name && !a.Pending && a.Error == "" {
			return true
		}
	}
	return false
}

func (m Model) answering(ref forge.ChangeRef) bool {
	for _, a := range m.opts.Answers.Load(ref) {
		if a.Pending {
			return true
		}
	}
	return false
}

// checkout resolves the change and checks it out for the agent.
type checkout struct {
	change *forge.Change
	dir    string
}

func (m Model) checkoutFn(req agent.Request) (func(context.Context) (checkout, error), error) {
	p, ok := m.opts.Providers[req.Summary.Ref.Account]
	if !ok {
		return nil, fmt.Errorf("no provider for account %s", req.Summary.Ref.Account)
	}
	cl, ok := p.(forge.Cloner)
	if !ok {
		return nil, errors.New("can't check out changes from this forge")
	}
	worktree := m.opts.Worktree
	return func(ctx context.Context) (checkout, error) {
		ref := req.Summary.Ref
		change := req.Change
		if change == nil {
			c, err := p.GetChange(ctx, ref)
			if err != nil {
				return checkout{}, err
			}
			change = c
		}
		src, err := cl.CloneSource(ctx, ref)
		if err != nil {
			return checkout{}, err
		}
		if src.HeadSHA == "" {
			src.HeadSHA = change.HeadSHA
		}
		dir, err := worktree(ctx, ref, src)
		return checkout{change, dir}, err
	}, nil
}

// askInline records the question as a pending answer and starts the agent
// in the background.
func (m *Model) askInline(req agent.Request, ag agent.Agent, question string) tea.Cmd {
	co, err := m.checkoutFn(req)
	if err != nil {
		m.setBanner(err.Error(), true)
		return nil
	}
	ref := req.Summary.Ref
	prev := m.opts.Answers.Load(ref)
	cont, lastHead, lastThread := false, "", ""
	var earlier []agent.Turn // the conversation this follows up on
	for _, a := range prev {
		ok := !a.Pending && a.Error == ""
		if a.Agent == ag.Name && ok {
			cont, lastHead, lastThread = ag.CanResume(), a.HeadSHA, state.ThreadID(a)
		}
		if req.Thread != "" && state.ThreadID(a) == req.Thread && ok {
			earlier = append(earlier, agent.Turn{Question: a.Question, Answer: a.Text})
		}
	}
	if cont && lastThread == req.Thread {
		earlier = nil // the session just had this conversation
	}
	ans := state.Answer{
		ID: state.NewID(), Parent: req.Thread, Position: req.Position, Focus: req.Focus, Question: strings.TrimSpace(question),
		Agent: ag.Name, Pending: true, AskedAt: m.now(),
	}
	if err := m.opts.Answers.Update(ref, func(as []state.Answer) []state.Answer { return append(as, ans) }); err != nil {
		m.setBanner("Couldn't save the question: "+err.Error(), true)
		return nil
	}
	m.setBanner(ag.Name+" is looking into it; the answer will appear inline (keep reviewing)", false)

	run := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
		defer cancel()
		done := func(text, head string, err error) tea.Msg {
			return answerDoneMsg{ref: ref, id: ans.ID, text: text, head: head, err: err}
		}
		c, err := co(ctx)
		if err != nil {
			return done("", "", err)
		}
		var prompt string
		if cont {
			prompt = agent.FollowUpPrompt(req.Focus, question, lastHead != "" && lastHead != c.change.HeadSHA, earlier)
		} else {
			prompt = agent.InlinePrompt(c.change, localdiff.BaseRef(ref), req.Focus, question, earlier)
		}
		cmd, err := ag.Headless(c.dir, prompt, cont)
		if err != nil {
			return done("", c.change.HeadSHA, err)
		}
		text, err := m.runHeadless(ctx, cmd)
		return done(text, c.change.HeadSHA, err)
	}
	changed := agent.AnswersChanged{Ref: ref}
	return tea.Batch(func() tea.Msg { return changed }, run)
}

// runHeadless runs cmd with ctx and returns its output.
func (m Model) runHeadless(ctx context.Context, cmd *exec.Cmd) (string, error) {
	if m.opts.RunHeadless != nil {
		return m.opts.RunHeadless(ctx, cmd)
	}
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...) //nolint:gosec // the user's configured agent
	c.Dir = cmd.Dir
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("no answer after %s", answerTimeout)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			lines := strings.Split(msg, "\n")
			return "", errors.New(lines[len(lines)-1])
		}
		return "", err
	}
	out := strings.TrimSpace(stdout.String())
	if len(out) > maxAnswer {
		out = out[:maxAnswer] + "\n[…answer truncated]"
	}
	if out == "" {
		return "", errors.New("the agent printed no answer")
	}
	return out, nil
}

func (m *Model) answerDone(msg answerDoneMsg) tea.Cmd {
	name := "The agent"
	err := m.opts.Answers.Update(msg.ref, func(as []state.Answer) []state.Answer {
		for i := range as {
			if as[i].ID != msg.id {
				continue
			}
			name = as[i].Agent
			as[i].Pending, as[i].HeadSHA, as[i].AnsweredAt = false, msg.head, m.now()
			if msg.err != nil {
				as[i].Error = msg.err.Error()
			} else {
				as[i].Text = msg.text
			}
		}
		return as
	})
	switch {
	case err != nil:
		m.setBanner("Couldn't save the answer: "+err.Error(), true)
	case msg.err != nil:
		m.setBanner(name+" couldn't answer about "+msg.ref.String()+": "+msg.err.Error(), true)
	default:
		m.setBanner(name+" answered your question about "+msg.ref.String(), false)
	}
	changed := agent.AnswersChanged{Ref: msg.ref}
	return func() tea.Msg { return changed }
}

func (m Model) now() time.Time {
	if m.opts.Inbox.Now != nil {
		return m.opts.Inbox.Now()
	}
	return time.Now()
}

// prepareAgent checks out the change and builds the interactive agent's
// command: a new conversation about question, or (cont) the last one.
func (m *Model) prepareAgent(req agent.Request, ag agent.Agent, question string, cont bool) tea.Cmd {
	co, err := m.checkoutFn(req)
	if err != nil {
		m.setBanner(err.Error(), true)
		return nil
	}
	m.setBanner("Checking out "+req.Summary.Ref.String()+" for "+ag.Name+"…", false)
	m.busy = true
	return func() tea.Msg {
		c, err := co(context.Background())
		if err != nil {
			return agentReadyMsg{err: err}
		}
		prompt := agent.Prompt(c.change, localdiff.BaseRef(req.Summary.Ref), req.Focus, question)
		cmd, err := ag.Command(c.dir, prompt, cont)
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
