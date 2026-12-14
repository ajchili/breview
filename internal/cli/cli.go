// Package cli wires breview's cobra commands.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/browser"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/forge/providers"
	"github.com/ajchili/breview/internal/highlight"
	"github.com/ajchili/breview/internal/inbox"
	"github.com/ajchili/breview/internal/localdiff"
	"github.com/ajchili/breview/internal/state"
	"github.com/ajchili/breview/internal/tui"
	tuiinbox "github.com/ajchili/breview/internal/tui/inbox"
)

// Deps are the side-effecting pieces commands use, injectable for tests.
type Deps struct {
	Store      auth.Store
	Getenv     func(string) string
	Run        auth.Runner      // runs gh / token_command
	RunInput   auth.InputRunner // runs glab's credential helper
	HTTPClient *http.Client
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	// ReadToken prompts for and returns a token. nil uses the terminal
	// (hidden input) or reads stdin when it is not a terminal.
	ReadToken func(prompt string) (string, error)
	// RunTUI runs the interactive inbox.
	RunTUI func(tui.Options) error
	// Version overrides the running version (tests). Empty uses the build's.
	Version string
	// UpdateAPIURL overrides the GitHub API used for updates (tests).
	UpdateAPIURL string
	// Executable overrides the binary that updates replace (tests).
	Executable string
}

// DefaultDeps returns production dependencies.
func DefaultDeps() Deps {
	return Deps{
		Store:      auth.Keyring{},
		Getenv:     os.Getenv,
		Run:        auth.ExecRunner,
		RunInput:   auth.ExecInputRunner,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		RunTUI:     tui.Run,
	}
}

type app struct {
	deps       Deps
	configPath string
}

// NewRootCmd builds the command tree.
func NewRootCmd(deps Deps) *cobra.Command {
	a := &app{deps: deps}
	if a.deps.ReadToken == nil {
		a.deps.ReadToken = a.readTokenDefault
	}

	root := &cobra.Command{
		Use:           "breview",
		Short:         "Review pull/merge requests from GitHub, GitLab and Gitea in your terminal",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          a.runTUI,
		Version:       a.version(),
	}
	root.SetIn(deps.Stdin)
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	root.PersistentFlags().StringVar(&a.configPath, "config", "", "config file (default $XDG_CONFIG_HOME/breview/config.yaml)")

	root.AddCommand(a.newAuthCmd(), a.newCacheCmd(), a.newUpdateCmd())
	return root
}

func (a *app) path() (string, error) {
	if a.configPath != "" {
		return a.configPath, nil
	}
	return config.DefaultPath()
}

func (a *app) load() (*config.Config, string, error) {
	p, err := a.path()
	if err != nil {
		return nil, "", err
	}
	c, err := config.Load(p)
	return c, p, err
}

func (a *app) resolver() auth.Resolver {
	return auth.Resolver{Store: a.deps.Store, Getenv: a.deps.Getenv, Run: a.deps.Run, RunInput: a.deps.RunInput}
}

func (a *app) runTUI(cmd *cobra.Command, _ []string) error {
	c, _, err := a.load()
	if err != nil {
		return err
	}
	if len(c.Accounts) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No accounts configured. Add one with:\n\n  breview auth add <name> --kind github|gitlab|gitea --host <host>")
		return nil
	}
	if a.deps.RunTUI == nil {
		return errors.New("TUI not available")
	}
	if err := config.ValidateUI(c.UI, highlight.StyleExists); err != nil {
		return err
	}
	cachePath, err := inbox.DefaultCachePath()
	if err != nil {
		return err
	}
	provs := providers.ForAccounts(c.Accounts, a.resolver(), a.deps.HTTPClient)
	byName := make(map[string]forge.Provider, len(provs))
	for _, p := range provs {
		byName[p.Account().Name] = p
	}
	viewed, err := state.NewViewed()
	if err != nil {
		viewed = nil // marks then last only for the session
	}
	drafts, err := state.NewDrafts()
	if err != nil {
		drafts = nil // commenting disabled rather than losing work
	}
	answers, err := state.NewAnswers()
	if err == nil {
		_ = answers.RecoverAll()
	} else {
		answers = nil // `a` then opens the agent in the terminal
	}
	opts := tui.Options{
		Providers:        byName,
		CollapsePatterns: c.CollapsePatterns,
		Viewed:           viewed,
		Drafts:           drafts,
		Theme:            c.UI.Theme,
		Syntax:           c.UI.Syntax,
		Agent:            c.Agent,
		Answers:          answers,
		Inbox: tuiinbox.Options{
			Initial:   inbox.LoadCache(cachePath),
			Fetch:     func(ctx context.Context) inbox.Snapshot { return inbox.Fetch(ctx, provs, nil) },
			SaveCache: func(s inbox.Snapshot) error { return inbox.SaveCache(cachePath, s) },
			OpenURL:   browser.Open,
			CheckUpdate: func(ctx context.Context) string {
				return a.backgroundUpdate(ctx, c.UpdateMode())
			},
			LookupReview: func(ctx context.Context, ref forge.ChangeRef, authored bool) (*forge.OwnReview, error) {
				p, ok := byName[ref.Account]
				if !ok {
					return nil, nil
				}
				return inbox.LookupOwnReview(ctx, p, ref, authored)
			},
		},
	}
	// The git fallback for oversized diffs needs git; without it those
	// files just point to the browser.
	if _, err := exec.LookPath("git"); err == nil {
		if cache, err := localdiff.NewCache(); err == nil {
			opts.Local = cache
			opts.Worktree = cache.Worktree // asking an agent works in a checkout
		}
	}
	return a.deps.RunTUI(opts)
}

func (a *app) readTokenDefault(prompt string) (string, error) {
	if f, ok := a.deps.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(a.deps.Stderr, prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(a.deps.Stderr)
		if err != nil {
			return "", fmt.Errorf("read token: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	// Non-interactive: take the first line of stdin, e.g. `echo $T | breview auth add ...`.
	line, err := bufio.NewReader(a.deps.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("read token from stdin: %w", err)
	}
	return strings.TrimSpace(line), nil
}
