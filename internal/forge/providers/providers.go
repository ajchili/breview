// Package providers constructs the forge.Provider for an account. It lives
// apart from package forge so the per-forge packages can import forge's types
// without an import cycle.
package providers

import (
	"fmt"
	"net/http"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/forge/gitea"
	"github.com/ajchili/breview/internal/forge/github"
	"github.com/ajchili/breview/internal/forge/gitlab"
	"github.com/ajchili/breview/internal/httpx"
)

// New returns the provider for acct.
func New(acct config.Account, token string, httpClient *http.Client) (forge.Provider, error) {
	switch acct.Kind {
	case config.GitHub:
		return github.New(acct, token, httpClient)
	case config.GitLab:
		return gitlab.New(acct, token, httpClient)
	case config.Gitea:
		return gitea.New(acct, token, httpClient), nil
	}
	return nil, fmt.Errorf("unsupported forge kind %q", acct.Kind)
}

// ForAccounts builds a provider per account. Accounts whose token or client
// can't be set up get a forge.Failed provider, so one broken account shows an
// error in the inbox instead of stopping the others.
func ForAccounts(accts []config.Account, tokens auth.Resolver, httpClient *http.Client) []forge.Provider {
	out := make([]forge.Provider, 0, len(accts))
	for _, a := range accts {
		token, src, err := tokens.Token(a)
		if err != nil {
			out = append(out, forge.Failed(a, err))
			continue
		}
		client := httpx.Client(httpClient, a.Name, AuthHint(a, src))
		var p forge.Provider
		if src == auth.SourceGlab {
			// glab's OAuth tokens expire mid-session, so the client asks
			// glab whenever it needs one (with its expiry, which Token
			// above doesn't return).
			ts := tokens.GlabTokenSource(a)
			p, err = gitlab.NewWithTokenSource(a, ts, client)
		} else {
			p, err = New(a, token, client)
		}
		if err != nil {
			out = append(out, forge.Failed(a, err))
			continue
		}
		out = append(out, p)
	}
	return out
}

// AuthHint tells the user how to replace a rejected token, based on where
// the account's token came from.
func AuthHint(a config.Account, src auth.Source) string {
	switch src {
	case auth.SourceEnv:
		return "Update " + auth.EnvVar(a.Name) + "."
	case auth.SourceGH:
		host := a.Host
		if host == "" {
			host = "github.com"
		}
		return "Run `gh auth refresh --hostname " + host + "` (or `gh auth login`)."
	case auth.SourceGlab:
		return "Run `glab auth login --hostname " + a.Host + "`."
	case auth.SourceCommand:
		return "Check the account's token_command (`breview auth list`)."
	case auth.SourceKeyring:
		return "Store a new token with `breview auth add " + a.Name + "`."
	}
	return ""
}
