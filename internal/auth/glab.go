package auth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/ajchili/breview/internal/config"
)

// glab has no `auth token` command, but it is a git credential helper:
// `glab auth git-credential get` prints the host's token (from glab's
// config or the OS keyring), renewing an expired OAuth token first. That
// covers both personal access tokens and `glab auth login --web`.

// Credential is a token from glab. OAuth tokens expire (GitLab's last
// two hours); Expiry is zero for personal access tokens.
type Credential struct {
	Token    string
	Username string
	Expiry   time.Time
}

// Glab asks glab for the account's credential.
func (r Resolver) Glab(acct config.Account) (Credential, error) {
	run := r.RunInput
	if run == nil {
		run = ExecInputRunner
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	login := fmt.Sprintf("run `glab auth login --hostname %s`", acct.Host)
	out, err := run(ctx, "protocol=https\nhost="+acct.Host+"\n\n", "glab", "auth", "git-credential", "get")
	if errors.Is(err, exec.ErrNotFound) {
		return Credential{}, fmt.Errorf("account %q uses glab, but the glab CLI is not installed or not in PATH", acct.Name)
	}
	if err != nil {
		return Credential{}, fmt.Errorf("glab has no login for %s (%s): %w", acct.Host, login, err)
	}
	var c Credential
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "password":
			c.Token = strings.TrimSpace(v)
		case "username":
			c.Username = v
		case "password_expiry_utc":
			if sec, err := strconv.ParseInt(v, 10, 64); err == nil {
				c.Expiry = time.Unix(sec, 0)
			}
		}
	}
	switch {
	case c.Token == "":
		return Credential{}, fmt.Errorf("glab has no login for %s (%s)", acct.Host, login)
	case c.Username == "gitlab-ci-token":
		return Credential{}, fmt.Errorf("glab is using a CI job token for %s, which can't review merge requests; use a personal access token or `glab auth login`", acct.Host)
	}
	return c, nil
}

// GlabTokenSource hands out the account's glab token, asking glab again
// shortly before an OAuth token expires.
func (r Resolver) GlabTokenSource(acct config.Account) oauth2.TokenSource {
	return oauth2.ReuseTokenSourceWithExpiry(nil, glabSource{r, acct}, time.Minute)
}

type glabSource struct {
	r    Resolver
	acct config.Account
}

func (s glabSource) Token() (*oauth2.Token, error) {
	c, err := s.r.Glab(s.acct)
	if err != nil {
		return nil, err
	}
	return &oauth2.Token{AccessToken: c.Token, TokenType: "Bearer", Expiry: c.Expiry}, nil
}
