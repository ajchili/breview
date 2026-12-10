package auth

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ajchili/breview/internal/config"
)

type fakeGlab struct {
	outs  []string // successive outputs
	err   error
	calls int
	stdin string
}

func (f *fakeGlab) run(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
	f.stdin = stdin
	if name != "glab" || strings.Join(args, " ") != "auth git-credential get" {
		return nil, errors.New("unexpected command " + name + " " + strings.Join(args, " "))
	}
	out := f.outs[min(f.calls, len(f.outs)-1)]
	f.calls++
	return []byte(out), f.err
}

var glabAcct = config.Account{Name: "gl", Kind: config.GitLab, Host: "gitlab.corp", Auth: config.AuthGlab}

func TestResolverGlab(t *testing.T) {
	f := &fakeGlab{outs: []string{"capability[]=authtype\nusername=oauth2\npassword=gloas-1\npassword_expiry_utc=4102444800\n"}}
	r := Resolver{Store: memStore{}, Getenv: noEnv, RunInput: f.run}
	tok, src, err := r.Token(glabAcct)
	if err != nil || tok != "gloas-1" || src != SourceGlab {
		t.Fatalf("got %q %q %v", tok, src, err)
	}
	if f.stdin != "protocol=https\nhost=gitlab.corp\n\n" {
		t.Errorf("stdin = %q", f.stdin)
	}
	c, _ := r.Glab(glabAcct)
	if c.Username != "oauth2" || !c.Expiry.Equal(time.Unix(4102444800, 0)) {
		t.Errorf("credential = %+v", c)
	}
	if SourceOf(glabAcct) != SourceGlab {
		t.Error("SourceOf")
	}
}

func TestResolverGlabErrors(t *testing.T) {
	cases := map[string]struct {
		f    *fakeGlab
		want string
	}{
		"not installed": {&fakeGlab{outs: []string{""}, err: exec.ErrNotFound}, "not installed"},
		"logged out":    {&fakeGlab{outs: []string{""}, err: errors.New("exit status 1")}, "glab auth login --hostname gitlab.corp"},
		"no password":   {&fakeGlab{outs: []string{"username=glab\n"}}, "glab auth login"},
		"job token":     {&fakeGlab{outs: []string{"username=gitlab-ci-token\npassword=x\n"}}, "CI job token"},
	}
	for name, c := range cases {
		r := Resolver{Store: memStore{}, Getenv: noEnv, RunInput: c.f.run}
		if _, _, err := r.Token(glabAcct); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestGlabTokenSourceRenewsNearExpiry(t *testing.T) {
	soon := time.Now().Add(30 * time.Second).Unix() // inside the one-minute margin
	later := time.Now().Add(2 * time.Hour).Unix()
	f := &fakeGlab{outs: []string{
		"username=oauth2\npassword=old\npassword_expiry_utc=" + itoa(soon) + "\n",
		"username=oauth2\npassword=new\npassword_expiry_utc=" + itoa(later) + "\n",
	}}
	ts := Resolver{RunInput: f.run}.GlabTokenSource(glabAcct)
	for i, want := range []string{"old", "new", "new"} {
		tok, err := ts.Token()
		if err != nil || tok.AccessToken != want {
			t.Fatalf("call %d: %v %v, want %s", i, tok, err, want)
		}
	}
	if f.calls != 2 {
		t.Errorf("glab ran %d times, want 2", f.calls)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
