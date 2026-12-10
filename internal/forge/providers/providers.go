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
		token, _, err := tokens.Token(a.Name)
		if err != nil {
			out = append(out, forge.Failed(a, err))
			continue
		}
		p, err := New(a, token, httpClient)
		if err != nil {
			out = append(out, forge.Failed(a, err))
			continue
		}
		out = append(out, p)
	}
	return out
}
