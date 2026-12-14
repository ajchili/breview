package tui

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
	"github.com/ajchili/breview/internal/tui/inbox"
)

// clonerProvider can be checked out.
type clonerProvider struct{ fakeProvider }

func (clonerProvider) CloneSource(context.Context, forge.ChangeRef) (forge.CloneSource, error) {
	return forge.CloneSource{URL: "https://h/o/r.git"}, nil
}

func agentModel(t *testing.T, ran *[]*exec.Cmd, checkedOut *forge.CloneSource) Model {
	t.Helper()
	item := forge.ChangeSummary{Ref: forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}, Title: "T", UpdatedAt: time.Now()}
	snap := data.Snapshot{Results: []data.AccountResult{{Account: "work", Items: []forge.ChangeSummary{item}, FetchedAt: time.Now()}}}
	m := New(Options{
		Providers: map[string]forge.Provider{"work": clonerProvider{}},
		Inbox:     inbox.Options{Initial: snap, Fetch: func(context.Context) data.Snapshot { return snap }},
		Worktree: func(_ context.Context, _ forge.ChangeRef, src forge.CloneSource) (string, error) {
			*checkedOut = src
			return "/wt/o/r/12", nil
		},
		LookPath: func(p string) (string, error) {
			if p == "opencode" {
				return "/bin/opencode", nil
			}
			return "", exec.ErrNotFound
		},
		ExecProcess: func(c *exec.Cmd, done tea.ExecCallback) tea.Cmd {
			*ran = append(*ran, c)
			return func() tea.Msg { return done(nil) }
		},
	})
	tm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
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

func TestAskAgentFromDetail(t *testing.T) {
	var ran []*exec.Cmd
	var src forge.CloneSource
	m := agentModel(t, &ran, &src)
	if m.detail == nil {
		t.Fatal("detail view not open")
	}

	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = drive(tm.(Model), cmd)
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "Ask opencode about o/r#12:") {
		t.Fatalf("no question prompt:\n%s", out)
	}
	m = typeText(m, "why the retry?")
	tm, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = tm.(Model)
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "Checking out o/r#12 for opencode") {
		t.Errorf("no progress banner:\n%s", out)
	}
	m = drive(m, cmd)

	if len(ran) != 1 {
		t.Fatalf("agent ran %d times", len(ran))
	}
	c := ran[0]
	if c.Dir != "/wt/o/r/12" || c.Args[0] != "opencode" || c.Args[1] != "--prompt" {
		t.Fatalf("cmd = %v in %s", c.Args, c.Dir)
	}
	prompt := c.Args[2]
	for _, want := range []string{"o/r#12 — Detail title", "git diff refs/breview/12/base...HEAD", "My question: why the retry?"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if src.HeadSHA != "h" {
		t.Errorf("checkout not pinned to the head: %+v", src)
	}
	if m.detail == nil || m.banner != "" || m.ask != nil {
		t.Errorf("after the agent exits: detail=%v banner=%q ask=%v", m.detail != nil, m.banner, m.ask)
	}

	// A resumes without asking.
	tm, cmd = m.Update(tea.KeyPressMsg{Code: 'A', Text: "A"})
	drive(tm.(Model), cmd)
	if len(ran) != 2 || strings.Join(ran[1].Args, " ") != "opencode --continue" {
		t.Errorf("resume = %v", ran[len(ran)-1].Args)
	}
}

func TestAskAgentEscCancelsAndMissingAgentExplains(t *testing.T) {
	var ran []*exec.Cmd
	var src forge.CloneSource
	m := agentModel(t, &ran, &src)
	tm, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = drive(tm.(Model), cmd)
	tm, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = tm.(Model)
	if m.ask != nil || m.detail == nil || len(ran) != 0 {
		t.Errorf("esc should close only the prompt: ask=%v detail=%v ran=%d", m.ask, m.detail != nil, len(ran))
	}

	m.opts.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	tm, _ = m.Update(agent.Request{Summary: forge.ChangeSummary{Ref: forge.ChangeRef{Account: "work", Repo: "o/r", Number: 12}}})
	m = tm.(Model)
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "no agent found") {
		t.Errorf("missing agent not explained:\n%s", out)
	}
}
