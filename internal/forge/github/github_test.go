package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ajchili/breview/internal/config"
)

func TestListReviewRequested(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/search/issues" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if q := r.URL.Query().Get("q"); q != reviewRequestedQuery {
			t.Errorf("q = %q", q)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("auth = %q", got)
		}
		page := r.URL.Query().Get("page")
		if page == "" || page == "1" {
			w.Header().Set("Link", fmt.Sprintf(`<%s/api/v3/search/issues?page=2>; rel="next"`, srvURL))
			fmt.Fprintf(w, `{"items":[{"number":7,"title":"Add thing","html_url":"https://ghe/o/r/pull/7",
				"repository_url":"%s/api/v3/repos/o/r","user":{"login":"alice"},"draft":true,
				"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z"}]}`, srvURL)
			return
		}
		fmt.Fprintf(w, `{"items":[{"number":9,"title":"Fix","html_url":"https://ghe/o/s/pull/9",
			"repository_url":"%s/api/v3/repos/o/s","user":{"login":"bob"},
			"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-03T00:00:00Z"}]}`, srvURL)
	}))
	defer srv.Close()
	srvURL = srv.URL

	acct := config.Account{Name: "ghe", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}
	p, err := New(acct, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListReviewRequested(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d items", len(got))
	}
	first := got[0]
	if first.Ref.String() != "o/r#7" || first.Ref.Account != "ghe" || first.Author != "alice" || !first.Draft {
		t.Errorf("first = %+v", first)
	}
	if got[1].Ref.Repo != "o/s" || got[1].Draft {
		t.Errorf("second = %+v", got[1])
	}
}

func TestRepoFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com/repos/o/r": "o/r",
		"https://ghe/api/v3/repos/org/x":   "org/x",
	} {
		if got, err := repoFromURL(in); err != nil || got != want {
			t.Errorf("repoFromURL(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := repoFromURL("https://api.github.com/users/o"); err == nil {
		t.Error("want error")
	}
}
