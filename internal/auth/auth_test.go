package auth

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
)

type memStore map[string]string

func (m memStore) Get(a string) (string, error) {
	t, ok := m[a]
	if !ok {
		return "", ErrNotFound
	}
	return t, nil
}
func (m memStore) Set(a, t string) error { m[a] = t; return nil }
func (m memStore) Delete(a string) error { delete(m, a); return nil }

func TestEnvVar(t *testing.T) {
	tests := map[string]string{
		"work-gh":    "BREVIEW_TOKEN_WORK_GH",
		"home_gitea": "BREVIEW_TOKEN_HOME_GITEA",
		"Corp2":      "BREVIEW_TOKEN_CORP2",
	}
	for in, want := range tests {
		if got := EnvVar(in); got != want {
			t.Errorf("EnvVar(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolverPrefersEnv(t *testing.T) {
	r := Resolver{
		Store:  memStore{"work-gh": "from-keyring"},
		Getenv: func(k string) string { return map[string]string{"BREVIEW_TOKEN_WORK_GH": " from-env\n"}[k] },
	}
	tok, src, err := r.Token(config.Account{Name: "work-gh"})
	if err != nil || tok != "from-env" || src != SourceEnv {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
}

func TestResolverFallsBackToKeyring(t *testing.T) {
	r := Resolver{Store: memStore{"a": "kt"}, Getenv: func(string) string { return "" }}
	tok, src, err := r.Token(config.Account{Name: "a"})
	if err != nil || tok != "kt" || src != SourceKeyring {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
}

func TestResolverMissing(t *testing.T) {
	r := Resolver{Store: memStore{}, Getenv: func(string) string { return "" }}
	_, src, err := r.Token(config.Account{Name: "a"})
	if !errors.Is(err, ErrNotFound) || src != SourceNone {
		t.Fatalf("got %q %v", src, err)
	}
}

type fakeRun struct {
	name string
	args []string
	out  string
	err  error
}

func (f *fakeRun) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.name, f.args = name, args
	return []byte(f.out), f.err
}

func noEnv(string) string { return "" }

func TestResolverGH(t *testing.T) {
	f := &fakeRun{out: "gho_abc\n"}
	r := Resolver{Store: memStore{"gh-acct": "ignored"}, Getenv: noEnv, Run: f.run}
	acct := config.Account{Name: "gh-acct", Kind: config.GitHub, Host: "ghe.corp", Auth: config.AuthGH, GHUser: "me2"}
	tok, src, err := r.Token(acct)
	if err != nil || tok != "gho_abc" || src != SourceGH {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
	if f.name != "gh" || !reflect.DeepEqual(f.args, []string{"auth", "token", "--hostname", "ghe.corp", "--user", "me2"}) {
		t.Errorf("ran %s %v", f.name, f.args)
	}
}

func TestResolverGHErrors(t *testing.T) {
	acct := config.Account{Name: "a", Kind: config.GitHub, Host: "github.com", Auth: config.AuthGH}

	r := Resolver{Store: memStore{}, Getenv: noEnv, Run: (&fakeRun{err: exec.ErrNotFound}).run}
	if _, _, err := r.Token(acct); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("missing gh: %v", err)
	}
	r.Run = (&fakeRun{err: errors.New("exit status 1: no oauth token")}).run
	if _, _, err := r.Token(acct); err == nil || !strings.Contains(err.Error(), "gh auth login --hostname github.com") {
		t.Errorf("logged out: %v", err)
	}
	r.Run = (&fakeRun{out: "  \n"}).run
	if _, _, err := r.Token(acct); err == nil {
		t.Error("empty token should fail")
	}
}

func TestResolverEnvOverridesGH(t *testing.T) {
	f := &fakeRun{out: "from-gh"}
	r := Resolver{Store: memStore{}, Getenv: func(string) string { return "from-env" }, Run: f.run}
	tok, src, _ := r.Token(config.Account{Name: "a", Auth: config.AuthGH})
	if tok != "from-env" || src != SourceEnv || f.name != "" {
		t.Errorf("got %q %q, gh ran: %v", tok, src, f.name != "")
	}
}

func TestResolverTokenCommand(t *testing.T) {
	f := &fakeRun{out: "secret\nextra line\n"}
	r := Resolver{Store: memStore{}, Getenv: noEnv, Run: f.run}
	tok, src, err := r.Token(config.Account{Name: "a", TokenCommand: "pass show forge | head -1"})
	if err != nil || tok != "secret" || src != SourceCommand {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
	if got := f.args[len(f.args)-1]; got != "pass show forge | head -1" {
		t.Errorf("command = %q", got)
	}
}

func TestExecRunnerIncludesStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	_, err := ExecRunner(context.Background(), "sh", "-c", "echo nope >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
	out, err := ExecRunner(context.Background(), "sh", "-c", "echo hi")
	if err != nil || string(out) != "hi\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestSourceOf(t *testing.T) {
	if SourceOf(config.Account{Auth: config.AuthGH}) != SourceGH ||
		SourceOf(config.Account{TokenCommand: "x"}) != SourceCommand ||
		SourceOf(config.Account{}) != SourceKeyring {
		t.Error("wrong source")
	}
}
