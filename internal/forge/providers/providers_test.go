package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/httpx"
)

func TestRejectedTokenExplainsFix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	accts := []config.Account{
		{Name: "home", Kind: config.Gitea, Host: "git.home.lan", APIURL: srv.URL + "/api/v1"},
		{Name: "work", Kind: config.GitHub, Host: "github.com", APIURL: srv.URL, Auth: config.AuthGH},
		{Name: "corp", Kind: config.GitLab, Host: "gl.example", APIURL: srv.URL + "/api/v4"},
	}
	res := auth.Resolver{
		Getenv: func(k string) string {
			if k == "BREVIEW_TOKEN_HOME" || k == "BREVIEW_TOKEN_CORP" {
				return "t"
			}
			return ""
		},
		Run: func(context.Context, string, ...string) ([]byte, error) { return []byte("gho_x\n"), nil },
	}
	provs := ForAccounts(accts, res, srv.Client())
	wants := []string{"Update BREVIEW_TOKEN_HOME.", "gh auth refresh --hostname github.com", "Update BREVIEW_TOKEN_CORP."}
	for i, p := range provs {
		_, err := p.ListReviewRequested(context.Background())
		var ae *httpx.AuthError
		if !errors.As(err, &ae) || !strings.Contains(err.Error(), wants[i]) {
			t.Errorf("%s: err = %v", accts[i].Name, err)
		}
	}
}

func TestAuthHintBySource(t *testing.T) {
	a := config.Account{Name: "work", Host: "ghe.corp"}
	for src, want := range map[auth.Source]string{
		auth.SourceKeyring: "breview auth add work",
		auth.SourceCommand: "token_command",
		auth.SourceGH:      "--hostname ghe.corp",
		auth.SourceEnv:     "BREVIEW_TOKEN_WORK",
	} {
		if got := AuthHint(a, src); !strings.Contains(got, want) {
			t.Errorf("%s: %q", src, got)
		}
	}
}
