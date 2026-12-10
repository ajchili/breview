package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ajchili/breview/internal/config"
)

func TestListReviewRequested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Private-Token"); got != "tok" {
			t.Errorf("token = %q", got)
		}
		switch r.URL.Path {
		case "/api/v4/user":
			fmt.Fprint(w, `{"id":1,"username":"kirin"}`)
		case "/api/v4/merge_requests":
			q := r.URL.Query()
			if q.Get("reviewer_username") != "kirin" || q.Get("state") != "opened" || q.Get("scope") != "all" {
				t.Errorf("query = %v", q)
			}
			if q.Get("page") == "1" {
				w.Header().Set("X-Next-Page", "2")
				fmt.Fprint(w, `[{"iid":12,"title":"Refactor","draft":true,
					"web_url":"https://gl.example/group/sub/proj/-/merge_requests/12",
					"author":{"username":"alice"},
					"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-02T00:00:00Z"}]`)
				return
			}
			fmt.Fprint(w, `[{"iid":3,"title":"Docs","web_url":"https://gl.example/team/app/-/merge_requests/3",
				"author":{"username":"bob"},"updated_at":"2026-12-03T00:00:00Z"}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	acct := config.Account{Name: "gl", Kind: config.GitLab, Host: "gl.example", APIURL: srv.URL + "/api/v4"}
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
	if got[0].Ref.String() != "group/sub/proj!12" || !got[0].Draft || got[0].Author != "alice" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Ref.Repo != "team/app" || got[1].Ref.Number != 3 || !got[1].CreatedAt.IsZero() {
		t.Errorf("second = %+v", got[1])
	}
}

func TestProjectPath(t *testing.T) {
	if got, err := projectPath("https://h/a/b/c/-/merge_requests/1"); err != nil || got != "a/b/c" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := projectPath("https://h/a/b/pull/1"); err == nil {
		t.Error("want error")
	}
}
