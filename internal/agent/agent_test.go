package agent

import (
	"errors"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

func onPath(names ...string) func(string) (string, error) {
	return func(p string) (string, error) {
		for _, n := range names {
			if p == n {
				return "/bin/" + n, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestResolve(t *testing.T) {
	if a, err := Resolve(config.Agent{}, onPath("claude", "opencode")); err != nil || a.Name != "claude" {
		t.Errorf("default = %+v, %v", a, err)
	}
	if a, err := Resolve(config.Agent{}, onPath("opencode")); err != nil || a.Name != "opencode" {
		t.Errorf("fallback = %+v, %v", a, err)
	}
	if _, err := Resolve(config.Agent{}, onPath()); err == nil || !strings.Contains(err.Error(), "no agent found") {
		t.Errorf("none: %v", err)
	}
	a, err := Resolve(config.Agent{Command: config.Args{"/opt/bin/opencode", "--model", "x"}}, onPath("/opt/bin/opencode"))
	if err != nil || a.Name != "opencode" || len(a.Args) != 3 {
		t.Errorf("configured = %+v, %v", a, err)
	}
	if _, err := Resolve(config.Agent{Command: config.Args{"aider"}}, onPath("claude")); err == nil {
		t.Error("a configured agent that isn't installed should fail, not fall back")
	}
}

func TestCommand(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		resume bool
		want   string
	}{
		{[]string{"claude"}, false, "claude PROMPT"},
		{[]string{"claude", "--model", "opus"}, true, "claude --model opus --continue"},
		{[]string{"opencode"}, false, "opencode --prompt PROMPT"},
		{[]string{"opencode"}, true, "opencode --continue"},
		{[]string{"aider", "--message={prompt}"}, false, "aider --message=PROMPT"},
		{[]string{"mytool", "-q"}, false, "mytool -q PROMPT"},
	} {
		a := Agent{Name: name(tc.args[0]), Args: tc.args}
		cmd, err := a.Command("/wt", "PROMPT", tc.resume)
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		if got := strings.Join(cmd.Args, " "); got != tc.want || cmd.Dir != "/wt" {
			t.Errorf("%v resume=%v: %q in %s, want %q", tc.args, tc.resume, got, cmd.Dir, tc.want)
		}
	}
	if _, err := (Agent{Name: "mytool", Args: []string{"mytool"}}).Command("/wt", "p", true); err == nil {
		t.Error("resume of an unknown agent should fail")
	}
}

func TestPrompt(t *testing.T) {
	c := &forge.Change{
		ChangeSummary: forge.ChangeSummary{
			Ref:   forge.ChangeRef{Kind: config.GitLab, Repo: "grp/app", Number: 7},
			Title: "Add retries", Author: "alice", URL: "https://gl/grp/app/-/merge_requests/7",
		},
		Body:         strings.Repeat("x", maxBody+10),
		SourceBranch: "feat", TargetBranch: "main",
	}
	p := Prompt(c, "refs/breview/7/base", "a.go, line 3 of the new version", "")
	for _, want := range []string{
		"reviewing a merge request", "MR: grp/app!7 — Add retries", "Author: @alice", "Branches: feat → main",
		"git diff refs/breview/7/base...HEAD", "description truncated", "looking at a.go, line 3",
		"Don't edit files", "Start with a short summary",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if q := Prompt(c, "b", "", "why?"); !strings.Contains(q, "My question: why?") || strings.Contains(q, "Start with a short summary") {
		t.Errorf("question prompt:\n%s", q)
	}
}

func TestHeadless(t *testing.T) {
	for _, tc := range []struct {
		a    Agent
		cont bool
		want string
	}{
		{Agent{Name: "claude", Args: []string{"claude", "--model", "opus"}}, false, "claude --model opus -p PROMPT " + claudeTools},
		{Agent{Name: "claude", Args: []string{"claude"}}, true, "claude -p PROMPT --continue " + claudeTools},
		{Agent{Name: "opencode", Args: []string{"opencode", "-m", "x/y"}}, false, "opencode run -m x/y PROMPT"},
		{Agent{Name: "opencode", Args: []string{"opencode"}}, true, "opencode run --continue PROMPT"},
		{Agent{Name: "aider", Args: []string{"aider"}, Ask: []string{"aider", "--message={prompt}", "--yes"}}, true, "aider --message=PROMPT --yes"},
	} {
		cmd, err := tc.a.Headless("/wt", "PROMPT", tc.cont)
		if err != nil {
			t.Errorf("%v: %v", tc.a.Args, err)
			continue
		}
		if got := strings.Join(cmd.Args, " "); got != tc.want || cmd.Dir != "/wt" {
			t.Errorf("%v cont=%v: %q, want %q", tc.a.Args, tc.cont, got, tc.want)
		}
	}
	plain := Agent{Name: "aider", Args: []string{"aider"}}
	if plain.CanAnswerInline() {
		t.Error("unknown agent without agent.ask can't answer inline")
	}
	if _, err := plain.Headless("/wt", "p", false); err == nil {
		t.Error("want error")
	}
}

func TestInlinePrompts(t *testing.T) {
	c := &forge.Change{ChangeSummary: forge.ChangeSummary{Ref: forge.ChangeRef{Repo: "o/r", Number: 1}, Title: "T"}}
	p := InlinePrompt(c, "base", "a.go, line 3", "", nil)
	if !strings.Contains(p, "My question: What does this change do") || !strings.Contains(p, "shown inline") {
		t.Errorf("inline prompt:\n%s", p)
	}
	f := FollowUpPrompt("b.go, line 9", "why?", true, nil)
	for _, want := range []string{"Another question", "moved to a newer commit", "looking at b.go, line 9", "My question: why?", "shown inline"} {
		if !strings.Contains(f, want) {
			t.Errorf("follow-up missing %q:\n%s", want, f)
		}
	}
	if strings.Contains(FollowUpPrompt("", "q", false, nil), "moved") {
		t.Error("unmoved follow-up mentions a move")
	}
}

func TestPromptsRecapTheConversation(t *testing.T) {
	c := &forge.Change{ChangeSummary: forge.ChangeSummary{Ref: forge.ChangeRef{Repo: "o/r", Number: 1}, Title: "T"}}
	earlier := []Turn{{Question: "why a lock?", Answer: "It guards the cache."}}
	p := InlinePrompt(c, "base", "a.go, line 3", "is it held too long?", earlier)
	f := FollowUpPrompt("a.go, line 3", "is it held too long?", false, earlier)
	for _, s := range []string{p, f} {
		for _, want := range []string{"Earlier in this conversation", "I asked: why a lock?", "You answered: It guards the cache.", "My question: is it held too long?"} {
			if !strings.Contains(s, want) {
				t.Errorf("missing %q:\n%s", want, s)
			}
		}
		if strings.Index(s, "Earlier") > strings.Index(s, "My question") {
			t.Errorf("recap should come before the question:\n%s", s)
		}
	}
	if !strings.Contains(InlinePrompt(c, "base", "", "", earlier), "Explain this part") {
		t.Error("an empty follow-up should ask to explain, not summarize the change")
	}
}
