package tui

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui/inbox"
)

// clonerProvider can be checked out.
type clonerProvider struct{ fakeProvider }

func (clonerProvider) CloneSource(context.Context, forge.ChangeRef) (forge.CloneSource, error) {
	return forge.CloneSource{URL: "https://h/o/r.git"}, nil
}

type agentHarness struct {
	ran      []*exec.Cmd // interactive
	headless []*exec.Cmd
	src      forge.CloneSource
	answer   string
	answers  *state.Answers
}

func agentModel(t *testing.T, h *agentHarness) Model {
	t.Helper()
	item := forge.ChangeSummary{Ref: forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}, Title: "T", UpdatedAt: time.Now()}
	snap := data.Snapshot{Results: []data.AccountResult{{Account: "work", Items: []forge.ChangeSummary{item}, FetchedAt: time.Now()}}}
	m := New(Options{
		Providers: map[string]forge.Provider{"work": clonerProvider{}},
		Inbox:     inbox.Options{Initial: snap, Fetch: func(context.Context) data.Snapshot { return snap }},
		Answers:   h.answers,
		Worktree: func(_ context.Context, _ forge.ChangeRef, src forge.CloneSource) (string, error) {
			h.src = src
			return "/wt/o/r/12", nil
		},
		LookPath: func(p string) (string, error) {
			if p == "opencode" {
				return "/bin/opencode", nil
			}
			return "", exec.ErrNotFound
		},
		ExecProcess: func(c *exec.Cmd, done tea.ExecCallback) tea.Cmd {
			h.ran = append(h.ran, c)
			return func() tea.Msg { return done(nil) }
		},
		RunHeadless: func(_ context.Context, c *exec.Cmd) (string, error) {
			h.headless = append(h.headless, c)
			if h.answer == "" {
				return "", errors.New("model overloaded")
			}
			return h.answer, nil
		},
	})
	tm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	m = tm.(Model)
	tm, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}) // open the detail view
	return drive(tm.(Model), cmd)
}

func typeText(m Model, s string) Model {
	for _, r := range s {
		tm, _ := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = tm.(Model)
	}
	return m
}

func ask(t *testing.T, m Model, question string) Model {
	t.Helper()
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = drive(tm.(Model), cmd)
	if m.ask == nil {
		t.Fatalf("no question prompt:\n%s", ansi.Strip(m.View().Content))
	}
	m = typeText(m, question)
	tm, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return drive(tm.(Model), cmd)
}

func TestAskInlineAnswersInTheView(t *testing.T) {
	h := &agentHarness{answers: &state.Answers{Dir: t.TempDir()}, answer: "Because the upstream API is **flaky**."}
	m := agentModel(t, h)
	ref := forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}

	m = ask(t, m, "why the retry?")
	if len(h.headless) != 1 || len(h.ran) != 0 {
		t.Fatalf("headless=%d interactive=%d", len(h.headless), len(h.ran))
	}
	c := h.headless[0]
	if c.Dir != "/wt/o/r/12" || strings.Join(c.Args[:2], " ") != "opencode run" || strings.Contains(strings.Join(c.Args, " "), "--continue") {
		t.Fatalf("first ask = %q in %s", c.Args, c.Dir)
	}
	prompt := c.Args[len(c.Args)-1]
	for _, want := range []string{"o/r#12 — Detail title", "My question: why the retry?", "shown inline"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if h.src.HeadSHA != "h" {
		t.Errorf("checkout not pinned to the head: %+v", h.src)
	}
	got := h.answers.Load(ref)
	if len(got) != 1 || got[0].Pending || got[0].Text != "Because the upstream API is **flaky**." || got[0].HeadSHA != "h" {
		t.Fatalf("stored = %+v", got)
	}
	out := ansi.Strip(m.View().Content)
	for _, want := range []string{"Agent answers (1)", "Q: why the retry?", "Because the upstream API is flaky.", "opencode answered your question about o/r#12"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}

	// A follow-up continues the conversation with a short prompt.
	m = ask(t, m, "is it bounded?")
	c = h.headless[1]
	if !strings.Contains(strings.Join(c.Args, " "), "run --continue") || strings.Contains(c.Args[len(c.Args)-1], "Detail body") {
		t.Errorf("follow-up = %q", c.Args)
	}
	if len(h.answers.Load(ref)) != 2 {
		t.Errorf("answers = %+v", h.answers.Load(ref))
	}

	// A opens the agent in the terminal, continuing that conversation.
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'A', Text: "A"})
	drive(tm.(Model), cmd)
	if len(h.ran) != 1 || strings.Join(h.ran[0].Args, " ") != "opencode --continue" {
		t.Errorf("A = %v", h.ran)
	}
}

func TestAskInlineFailureIsShown(t *testing.T) {
	h := &agentHarness{answers: &state.Answers{Dir: t.TempDir()}} // RunHeadless fails
	m := ask(t, agentModel(t, h), "")
	got := h.answers.Load(forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12})
	if len(got) != 1 || got[0].Error != "model overloaded" || got[0].Pending {
		t.Fatalf("stored = %+v", got)
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "⚠ model overloaded") || !strings.Contains(out, "Q: (explain this)") {
		t.Errorf("view:\n%s", out)
	}
}

func TestOneInlineQuestionAtATime(t *testing.T) {
	h := &agentHarness{answers: &state.Answers{Dir: t.TempDir()}, answer: "x"}
	m := agentModel(t, h)
	ref := forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}
	_ = h.answers.Update(ref, func([]state.Answer) []state.Answer {
		return []state.Answer{{ID: "1", Agent: "opencode", Pending: true}}
	})
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = drive(tm.(Model), cmd)
	if m.ask != nil || !strings.Contains(m.banner, "still answering") {
		t.Errorf("ask=%v banner=%q", m.ask != nil, m.banner)
	}
}

func TestWithoutAnswerStoreAOpensTheTerminal(t *testing.T) {
	h := &agentHarness{} // no answers store: the old interactive flow
	m := ask(t, agentModel(t, h), "why the retry?")
	if len(h.ran) != 1 || h.ran[0].Args[1] != "--prompt" || !strings.Contains(h.ran[0].Args[2], "My question: why the retry?") {
		t.Fatalf("ran = %v", h.ran)
	}
	if m.detail == nil || m.banner != "" {
		t.Errorf("after the agent exits: detail=%v banner=%q", m.detail != nil, m.banner)
	}
	// A with no conversation yet starts one.
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'A', Text: "A"})
	drive(tm.(Model), cmd)
	if len(h.ran) != 2 || h.ran[1].Args[1] != "--prompt" {
		t.Errorf("A = %v", h.ran[len(h.ran)-1].Args)
	}
}

func TestAskAgentEscCancelsAndMissingAgentExplains(t *testing.T) {
	h := &agentHarness{answers: &state.Answers{Dir: t.TempDir()}}
	m := agentModel(t, h)
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = drive(tm.(Model), cmd)
	tm, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = tm.(Model)
	if m.ask != nil || m.detail == nil || len(h.headless) != 0 {
		t.Errorf("esc should close only the prompt: ask=%v detail=%v ran=%d", m.ask, m.detail != nil, len(h.headless))
	}

	m.opts.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	tm, _ = m.Update(agent.Request{Summary: forge.ChangeSummary{Ref: forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}}})
	m = tm.(Model)
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "no agent found") {
		t.Errorf("missing agent not explained:\n%s", out)
	}
}

func TestFollowUpJoinsTheConversation(t *testing.T) {
	h := &agentHarness{answers: &state.Answers{Dir: t.TempDir()}, answer: "Yes, three tries."}
	m := agentModel(t, h)
	ref := forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}
	pos := &forge.Position{Path: "x.go", Side: forge.SideNew, Line: 4}
	_ = h.answers.Update(ref, func([]state.Answer) []state.Answer {
		return []state.Answer{
			{ID: "t1", Agent: "opencode", Question: "why the retry?", Text: "The API is flaky.", Position: pos, Focus: "x.go, line 4"},
			{ID: "o1", Agent: "opencode", Question: "something else", Text: "Unrelated."},
		}
	})
	followUp := func(question string) string {
		t.Helper()
		req := agent.Request{Summary: forge.ChangeSummary{Ref: ref}, Position: pos, Focus: "x.go, line 4", Thread: "t1"}
		tm, cmd := m.Update(req)
		m = drive(tm.(Model), cmd)
		if m.ask == nil || !strings.Contains(m.ask.input.Prompt, "Follow up with opencode") {
			t.Fatalf("prompt = %+v", m.ask)
		}
		m = typeText(m, question)
		tm, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = drive(tm.(Model), cmd)
		c := h.headless[len(h.headless)-1]
		if !strings.Contains(strings.Join(c.Args, " "), "run --continue") {
			t.Errorf("args = %q", c.Args)
		}
		return c.Args[len(c.Args)-1]
	}

	// The session last discussed something else, so the thread is recapped.
	p := followUp("is it bounded?")
	for _, want := range []string{"I asked: why the retry?", "You answered: The API is flaky.", "My question: is it bounded?"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q:\n%s", want, p)
		}
	}
	got := h.answers.Load(ref)
	if len(got) != 3 || got[2].Parent != "t1" || got[2].Position == nil || got[2].Position.Line != 4 || got[2].Text != "Yes, three tries." {
		t.Fatalf("stored = %+v", got)
	}

	// Right after it, the session already has the thread in mind.
	if p := followUp("how long between tries?"); strings.Contains(p, "I asked:") {
		t.Errorf("needless recap:\n%s", p)
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "Agent answers (2)") || strings.Count(out, "── follow-up") != 2 {
		t.Errorf("detail view:\n%s", out)
	}
}
