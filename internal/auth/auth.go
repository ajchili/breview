// Package auth stores and resolves per-account API tokens.
//
// By default tokens live in the OS keyring under service "breview", keyed by
// account name. An account can instead take its token from the gh CLI
// (auth: gh), the glab CLI (auth: glab) or any command (token_command). An
// environment variable
// BREVIEW_TOKEN_<NAME> overrides all of these, which covers CI and headless
// machines.
package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/ajchili/breview/internal/config"
)

const service = "breview"

// Source says where a token was found.
type Source string

// Token sources.
const (
	SourceEnv     Source = "env"
	SourceKeyring Source = "keyring"
	SourceGH      Source = "gh"
	SourceGlab    Source = "glab"
	SourceCommand Source = "command"
	SourceNone    Source = "none"
)

// ErrNotFound means no token is stored for the account.
var ErrNotFound = errors.New("no token found")

// Store is the keyring operations breview needs. It exists so tests can
// substitute an in-memory store.
type Store interface {
	Get(account string) (string, error)
	Set(account, token string) error
	Delete(account string) error
}

// Keyring is the OS keyring store.
type Keyring struct{}

// Get returns the stored token or ErrNotFound.
func (Keyring) Get(account string) (string, error) {
	t, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return t, err
}

// Set stores the token.
func (Keyring) Set(account, token string) error {
	return keyring.Set(service, account, token)
}

// Delete removes the token. A missing token is not an error.
func (Keyring) Delete(account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// EnvVar returns the environment variable name checked for an account's
// token, e.g. "work-gh" → "BREVIEW_TOKEN_WORK_GH".
func EnvVar(account string) string {
	var b strings.Builder
	b.WriteString("BREVIEW_TOKEN_")
	for _, r := range strings.ToUpper(account) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Runner executes an external command and returns its stdout. Tests
// substitute a fake.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner runs commands with os/exec. A failing command's stderr is
// included in the error.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return ExecInputRunner(ctx, "", name, args...)
}

// InputRunner is a Runner that also feeds the command stdin.
type InputRunner func(ctx context.Context, stdin, name string, args ...string) ([]byte, error)

// ExecInputRunner is ExecRunner with stdin.
func ExecInputRunner(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out, nil
}

// commandTimeout bounds gh / token_command so a hung helper can't freeze
// startup.
const commandTimeout = 15 * time.Second

// Resolver finds tokens. The BREVIEW_TOKEN_<NAME> environment variable always
// wins; otherwise the account's configured source is used (gh, a token
// command, or the keyring).
type Resolver struct {
	Store  Store
	Getenv func(string) string // defaults to os.Getenv
	Run    Runner              // defaults to ExecRunner
	// RunInput runs glab's credential helper; defaults to ExecInputRunner.
	RunInput InputRunner
}

// Token returns the account's token and where it came from.
func (r Resolver) Token(acct config.Account) (string, Source, error) {
	getenv := r.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if t := strings.TrimSpace(getenv(EnvVar(acct.Name))); t != "" {
		return t, SourceEnv, nil
	}
	switch {
	case acct.Auth == config.AuthGH:
		return r.fromGH(acct)
	case acct.Auth == config.AuthGlab:
		c, err := r.Glab(acct)
		return c.Token, SourceGlab, err
	case acct.TokenCommand != "":
		return r.fromCommand(acct)
	}
	return r.fromKeyring(acct.Name)
}

// SourceOf reports where Token would look without running anything, for
// display and for deciding whether a keyring entry exists to delete.
func SourceOf(acct config.Account) Source {
	switch {
	case acct.Auth == config.AuthGH:
		return SourceGH
	case acct.Auth == config.AuthGlab:
		return SourceGlab
	case acct.TokenCommand != "":
		return SourceCommand
	}
	return SourceKeyring
}

func (r Resolver) run(name string, args ...string) ([]byte, error) {
	run := r.Run
	if run == nil {
		run = ExecRunner
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return run(ctx, name, args...)
}

// GHArgs returns the `gh auth token` arguments for an account.
func GHArgs(acct config.Account) []string {
	args := []string{"auth", "token", "--hostname", acct.Host}
	if acct.GHUser != "" {
		args = append(args, "--user", acct.GHUser)
	}
	return args
}

func (r Resolver) fromGH(acct config.Account) (string, Source, error) {
	out, err := r.run("gh", GHArgs(acct)...)
	if errors.Is(err, exec.ErrNotFound) {
		return "", SourceGH, fmt.Errorf("account %q uses gh, but the gh CLI is not installed or not in PATH", acct.Name)
	}
	if err != nil {
		return "", SourceGH, fmt.Errorf("gh has no token for %s (run `gh auth login --hostname %s`): %w", acct.Host, acct.Host, err)
	}
	t := strings.TrimSpace(string(out))
	if t == "" {
		return "", SourceGH, fmt.Errorf("gh returned an empty token for %s (run `gh auth login --hostname %s`)", acct.Host, acct.Host)
	}
	return t, SourceGH, nil
}

func (r Resolver) fromCommand(acct config.Account) (string, Source, error) {
	shell, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		shell, flag = "cmd", "/C"
	}
	out, err := r.run(shell, flag, acct.TokenCommand)
	if err != nil {
		return "", SourceCommand, fmt.Errorf("token_command for account %q failed: %w", acct.Name, err)
	}
	// Use the first line so helpers that print extra trailing info still work.
	t, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if t = strings.TrimSpace(t); t == "" {
		return "", SourceCommand, fmt.Errorf("token_command for account %q printed nothing", acct.Name)
	}
	return t, SourceCommand, nil
}

func (r Resolver) fromKeyring(account string) (string, Source, error) {
	t, err := r.Store.Get(account)
	if errors.Is(err, ErrNotFound) {
		return "", SourceNone, fmt.Errorf("%w for account %q: run `breview auth add %s` or set %s", ErrNotFound, account, account, EnvVar(account))
	}
	if err != nil {
		return "", SourceNone, fmt.Errorf("read keyring for account %q (set %s if no keyring is available): %w", account, EnvVar(account), err)
	}
	return t, SourceKeyring, nil
}
