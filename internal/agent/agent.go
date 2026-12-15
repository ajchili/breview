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

// Request asks the app to put a question to the agent about a change.
// Views send it.
type Request struct {
	Summary forge.ChangeSummary
	// Change is the loaded change, if the view has it.
	Change *forge.Change
	// Focus describes what the user is looking at, e.g.
	// "internal/x.go, lines 10–14 of the new version". Optional.
	Focus string
	// Position is the line or selection Focus describes; the answer is
	// shown there. Optional.
	Position *forge.Position
	// Interactive opens the agent in the terminal (continuing the inline
	// conversation, if any) instead of answering inline.
	Interactive bool
	// Thread is the ID of the inline answer this question follows up on;
	// the reply joins that conversation. Optional.
	Thread string
}

// Turn is an earlier question and answer in an inline conversation.
type Turn struct{ Question, Answer string }

// AnswersChanged tells views that a change's inline answers changed.
type AnswersChanged struct{ Ref forge.ChangeRef }

// Agent is a resolved agent command.
type Agent struct {
	// Name is the program's base name ("claude", "opencode", …).
	Name string
	Args []string
	// Ask is the configured headless command (agent.ask), if any.
	Ask []string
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
		return Agent{Name: name(cfg.Command[0]), Args: cfg.Command, Ask: cfg.Ask}, nil
	}
	for _, d := range defaults {
		if _, err := lookPath(d); err == nil {
			return Agent{Name: d, Args: []string{d}, Ask: cfg.Ask}, nil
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
		args = substitute(args, prompt)
	}
	cmd := exec.Command(a.Args[0], args...) //nolint:gosec // the user's configured agent
	cmd.Dir = dir
	return cmd, nil
}

// CanAnswerInline reports whether the agent can answer without taking
// over the terminal.
func (a Agent) CanAnswerInline() bool {
	return a.Name == "claude" || a.Name == "opencode" || len(a.Ask) > 0
}

// claudeTools are what Claude Code may use when answering inline: reading
// the code and the change's history, nothing that writes.
const claudeTools = "--allowedTools=Read,Grep,Glob,Bash(git diff:*),Bash(git log:*),Bash(git show:*),Bash(git blame:*)"

// Headless returns the command that answers prompt non-interactively in
// dir, printing the answer. cont continues the last conversation there
// (claude and opencode only; others always get the full prompt).
func (a Agent) Headless(dir, prompt string, cont bool) (*exec.Cmd, error) {
	extra := a.Args[1:]
	var args []string
	switch {
	case len(a.Ask) > 0:
		args = substitute(a.Ask[1:], prompt)
		cmd := exec.Command(a.Ask[0], args...) //nolint:gosec // the user's configured agent
		cmd.Dir = dir
		return cmd, nil
	case a.Name == "claude":
		args = append(append(args, extra...), "-p", prompt)
		if cont {
			args = append(args, "--continue")
		}
		args = append(args, claudeTools)
	case a.Name == "opencode":
		args = append([]string{"run"}, extra...)
		if cont {
			args = append(args, "--continue")
		}
		args = append(args, prompt)
	default:
		return nil, fmt.Errorf("set agent.ask in config.yaml to get inline answers from %s", a.Name)
	}
	cmd := exec.Command(a.Args[0], args...) //nolint:gosec // the user's configured agent
	cmd.Dir = dir
	return cmd, nil
}

// substitute replaces "{prompt}" in args, or appends prompt.
func substitute(args []string, prompt string) []string {
	out := append([]string(nil), args...)
	replaced := false
	for i, arg := range out {
		if strings.Contains(arg, "{prompt}") {
			out[i] = strings.ReplaceAll(arg, "{prompt}", prompt)
			replaced = true
		}
	}
	if !replaced {
		out = append(out, prompt)
	}
	return out
}

// inlineNote asks for answers that fit next to the code.
const inlineNote = "Your answer is shown inline in a terminal code review, next to the code. " +
	"Keep it short and direct: a few sentences or a short list, light markdown, no headings. " +
	"Point to files and lines when it helps."

// InlinePrompt is the first inline question about a change: the full
// context, the question, and a request for a short answer.
// earlier is the conversation so far when question is a follow-up.
func InlinePrompt(c *forge.Change, baseRef, focus, question string, earlier []Turn) string {
	if strings.TrimSpace(question) == "" {
		question = "What does this change do, and does anything in it look risky?"
		if len(earlier) > 0 {
			question = followUpDefault
		}
	}
	return prompt(c, baseRef, focus, recap(earlier), question) + "\n" + inlineNote + "\n"
}

const followUpDefault = "Explain this part of the change, and whether anything here looks wrong."

// maxRecap caps each earlier answer quoted back to the agent.
const maxRecap = 2000

// recap restates earlier turns, for an agent that doesn't remember them.
func recap(earlier []Turn) string {
	if len(earlier) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Earlier in this conversation:\n")
	for _, t := range earlier {
		q, a := strings.TrimSpace(t.Question), strings.TrimSpace(t.Answer)
		if q == "" {
			q = "(explain this)"
		}
		if len(a) > maxRecap {
			a = a[:maxRecap] + " […]"
		}
		fmt.Fprintf(&b, "\nI asked: %s\nYou answered: %s\n", q, a)
	}
	return b.String()
}

// FollowUpPrompt is a later inline question in the same agent session.
// moved says the checkout was updated to a newer head since the last one.
// earlier recaps the thread this question follows up on, when the session
// has since moved on to other questions.
func FollowUpPrompt(focus, question string, moved bool, earlier []Turn) string {
	var b strings.Builder
	b.WriteString("Another question about the same change.")
	if moved {
		b.WriteString(" The checkout has moved to a newer commit of the change since your last answer; re-read what you need.")
	}
	b.WriteString("\n")
	if focus != "" {
		fmt.Fprintf(&b, "I'm looking at %s.\n", focus)
	}
	if strings.TrimSpace(question) == "" {
		question = followUpDefault
	}
	if len(earlier) > 0 {
		b.WriteString("\n" + recap(earlier) + "\nA follow-up on that. ")
	}
	fmt.Fprintf(&b, "My question: %s\n\n%s\n", strings.TrimSpace(question), inlineNote)
	return b.String()
}

// maxBody caps the description included in the prompt.
const maxBody = 8000

// Prompt is the agent's first message: what the change is, how to see it
// in the checkout, what the user is looking at and their question.
func Prompt(c *forge.Change, baseRef, focus, question string) string {
	return prompt(c, baseRef, focus, "", question)
}

// prompt is Prompt with earlier conversation (recap) before the question.
func prompt(c *forge.Change, baseRef, focus, recap, question string) string {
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
	if recap != "" {
		b.WriteString("\n" + recap)
	}
	if q := strings.TrimSpace(question); q != "" {
		fmt.Fprintf(&b, "\nMy question: %s\n", q)
	} else {
		b.WriteString("\nStart with a short summary of what this change does and anything that looks risky, then wait for my questions.\n")
	}
	return b.String()
}
