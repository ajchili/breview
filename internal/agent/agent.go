// Package agent hands a change to a coding agent CLI (Claude Code,
// OpenCode, or any other) so the user can ask it questions. The agent runs
// in the terminal, in a checkout of the change's head, with the change's
// context as its first message.
package agent

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

// Request asks the app to open the agent on a change. Views send it.
type Request struct {
	Summary forge.ChangeSummary
	// Change is the loaded change, if the view has it.
	Change *forge.Change
	// Focus describes what the user is looking at, e.g.
	// "internal/x.go, lines 10–14 of the new version". Optional.
	Focus string
	// Resume continues the agent's last conversation in this change's
	// checkout instead of starting a new one.
	Resume bool
}

// Agent is a resolved agent command.
type Agent struct {
	// Name is the program's base name ("claude", "opencode", …).
	Name string
	Args []string
}

// Known agents, tried in this order when none is configured.
var defaults = []string{"claude", "opencode"}

// Resolve picks the configured agent, or the first known one on PATH.
func Resolve(cfg config.Agent, lookPath func(string) (string, error)) (Agent, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if len(cfg.Command) > 0 {
		if _, err := lookPath(cfg.Command[0]); err != nil {
			return Agent{}, fmt.Errorf("agent %q not found on PATH (agent.command in config.yaml)", cfg.Command[0])
		}
		return Agent{Name: name(cfg.Command[0]), Args: cfg.Command}, nil
	}
	for _, d := range defaults {
		if _, err := lookPath(d); err == nil {
			return Agent{Name: d, Args: []string{d}}, nil
		}
	}
	return Agent{}, errors.New("no agent found: install Claude Code (claude) or OpenCode (opencode), or set agent.command in config.yaml")
}

func name(program string) string {
	return strings.TrimSuffix(filepath.Base(program), filepath.Ext(program))
}

// CanResume reports whether the agent can continue its last conversation.
func (a Agent) CanResume() bool { return a.Name == "claude" || a.Name == "opencode" }

// Command returns the agent's command line, run in dir: a new conversation
// that starts with prompt, or (resume) the last one in dir.
//
// Claude Code takes the prompt as an argument and OpenCode as --prompt.
// For other agents an argument "{prompt}" is replaced with it, or it is
// appended.
func (a Agent) Command(dir, prompt string, resume bool) (*exec.Cmd, error) {
	args := append([]string(nil), a.Args[1:]...)
	switch {
	case resume && !a.CanResume():
		return nil, fmt.Errorf("breview doesn't know how to resume a %s conversation", a.Name)
	case resume:
		args = append(args, "--continue")
	case a.Name == "claude":
		args = append(args, prompt)
	case a.Name == "opencode":
		args = append(args, "--prompt", prompt)
	default:
		replaced := false
		for i, arg := range args {
			if strings.Contains(arg, "{prompt}") {
				args[i] = strings.ReplaceAll(arg, "{prompt}", prompt)
				replaced = true
			}
		}
		if !replaced {
			args = append(args, prompt)
		}
	}
	cmd := exec.Command(a.Args[0], args...) //nolint:gosec // the user's configured agent
	cmd.Dir = dir
	return cmd, nil
}

// maxBody caps the description included in the prompt.
const maxBody = 8000

// Prompt is the agent's first message: what the change is, how to see it
// in the checkout, what the user is looking at and their question.
func Prompt(c *forge.Change, baseRef, focus, question string) string {
	kind, noun := "pull request", "PR"
	if c.Ref.Kind == config.GitLab {
		kind, noun = "merge request", "MR"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "I'm reviewing a %s and have questions about it. The current directory is a checkout of its latest commit (detached HEAD).\n\n", kind)
	fmt.Fprintf(&b, "%s: %s — %s\n", noun, c.Ref, c.Title)
	if c.Author != "" {
		fmt.Fprintf(&b, "Author: @%s\n", c.Author)
	}
	if c.URL != "" {
		fmt.Fprintf(&b, "URL: %s\n", c.URL)
	}
	if c.SourceBranch != "" || c.TargetBranch != "" {
		fmt.Fprintf(&b, "Branches: %s → %s\n", c.SourceBranch, c.TargetBranch)
	}
	fmt.Fprintf(&b, "See the change with: git diff %s...HEAD  (git log %s..HEAD for its commits)\n", baseRef, baseRef)
	if body := strings.TrimSpace(c.Body); body != "" {
		if len(body) > maxBody {
			body = body[:maxBody] + "\n[…description truncated]"
		}
		fmt.Fprintf(&b, "\nDescription:\n%s\n", body)
	}
	if focus != "" {
		fmt.Fprintf(&b, "\nI'm currently looking at %s.\n", focus)
	}
	b.WriteString("\nAnswer my questions about this change; read the diff and the surrounding code as needed. " +
		"Don't edit files, commit or push unless I ask you to.\n")
	if q := strings.TrimSpace(question); q != "" {
		fmt.Fprintf(&b, "\nMy question: %s\n", q)
	} else {
		b.WriteString("\nStart with a short summary of what this change does and anything that looks risky, then wait for my questions.\n")
	}
	return b.String()
}
