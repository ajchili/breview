// Package cli wires breview's cobra commands.
package cli

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/config"
)

// Deps are the side-effecting pieces commands use, injectable for tests.
type Deps struct {
	Store      auth.Store
	Getenv     func(string) string
	HTTPClient *http.Client
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	// ReadToken prompts for and returns a token. nil uses the terminal
	// (hidden input) or reads stdin when it is not a terminal.
	ReadToken func(prompt string) (string, error)
}

// DefaultDeps returns production dependencies.
func DefaultDeps() Deps {
	return Deps{
		Store:      auth.Keyring{},
		Getenv:     os.Getenv,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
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
	}
	root.SetIn(deps.Stdin)
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	root.PersistentFlags().StringVar(&a.configPath, "config", "", "config file (default $XDG_CONFIG_HOME/breview/config.yaml)")

	root.AddCommand(a.newAuthCmd())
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
	return auth.Resolver{Store: a.deps.Store, Getenv: a.deps.Getenv}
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
	fmt.Fprintf(cmd.OutOrStdout(), "%d account(s) configured. The review inbox TUI is not built yet.\n", len(c.Accounts))
	return nil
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
