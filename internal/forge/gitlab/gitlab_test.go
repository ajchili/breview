package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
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

func TestGetChangeAndChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The project path is URL-encoded into one segment.
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/group%2Fproj/merge_requests/12":
			fmt.Fprint(w, `{"iid":12,"title":"T","description":"body","state":"merged","draft":false,
				"source_branch":"feat","target_branch":"main","sha":"h1","changes_count":"4",
				"diff_refs":{"base_sha":"b1","head_sha":"h1","start_sha":"s1"},
				"labels":["ui"],"author":{"username":"alice"},"web_url":"https://gl/group/proj/-/merge_requests/12",
				"reviewers":[{"username":"bob"},{"username":"carol"},{"username":"dave"}],
				"head_pipeline":{"id":99,"status":"failed"}}`)
		case "/api/v4/projects/group%2Fproj/merge_requests/12/reviewers":
			fmt.Fprint(w, `[{"user":{"username":"bob"},"state":"requested_changes"},
				{"user":{"username":"carol"},"state":"unreviewed"},
				{"user":{"username":"dave"},"state":"reviewed"}]`)
		case "/api/v4/projects/group%2Fproj/merge_requests/12/approvals":
			fmt.Fprint(w, `{"approved_by":[{"user":{"username":"erin"}}]}`)
		case "/api/v4/projects/group%2Fproj/pipelines/99/jobs":
			fmt.Fprint(w, `[{"name":"build","status":"success","stage":"build"},
				{"name":"flaky","status":"failed","stage":"test","allow_failure":true},
				{"name":"deploy","status":"manual","stage":"deploy"}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	acct := config.Account{Name: "gl", Kind: config.GitLab, Host: "gl", APIURL: srv.URL + "/api/v4", Username: "me"}
	p, err := New(acct, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ref := forge.ChangeRef{Account: "gl", Kind: config.GitLab, Host: "gl", Repo: "group/proj", Number: 12}
	c, err := p.GetChange(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != forge.StateMerged || c.StartSHA != "s1" || c.BaseSHA != "b1" || c.ChangedFiles != 4 || c.Additions != -1 || c.Author != "alice" {
		t.Errorf("change = %+v", c)
	}
	want := []forge.Reviewer{
		{Name: "bob", State: forge.ReviewChangesRequested},
		{Name: "carol", State: forge.ReviewPending},
		{Name: "dave", State: forge.ReviewCommented},
		{Name: "erin", State: forge.ReviewApproved},
	}
	if len(c.Reviewers) != len(want) {
		t.Fatalf("reviewers = %+v", c.Reviewers)
	}
	for i := range want {
		if c.Reviewers[i].Name != want[i].Name || c.Reviewers[i].State != want[i].State {
			t.Errorf("[%d] = %+v, want %+v", i, c.Reviewers[i], want[i])
		}
	}

	checks, err := p.GetChecks(context.Background(), ref, c.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 3 || checks[1].Status != forge.CheckFailure || !checks[1].Optional || checks[2].Status != forge.CheckNeutral {
		t.Errorf("checks = %+v", checks)
	}
}
