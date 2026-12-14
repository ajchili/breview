package gitea

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

func TestListReviewRequested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/issues/search" {
			t.Errorf("path = %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("review_requested") != "true" || q.Get("type") != "pulls" || q.Get("state") != "open" {
			t.Errorf("query = %v", q)
		}
		if got := r.Header.Get("Authorization"); got != "token tok" {
			t.Errorf("auth = %q", got)
		}
		// Page 1 is full (50), page 2 has one more item.
		n := pageSize
		if q.Get("page") == "2" {
			n = 1
		}
		items := make([]map[string]any, n)
		for i := range items {
			items[i] = map[string]any{
				"number":       i + 1,
				"title":        "PR " + strconv.Itoa(i+1),
				"html_url":     "https://git.home.lan/team/app/pulls/" + strconv.Itoa(i+1),
				"user":         map[string]any{"login": "alice"},
				"repository":   map[string]any{"full_name": "team/app"},
				"pull_request": map[string]any{"draft": i == 0},
				"updated_at":   "2026-12-02T00:00:00Z",
			}
		}
		json.NewEncoder(w).Encode(items)
	}))
	defer srv.Close()

	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "git.home.lan", APIURL: srv.URL + "/api/v1"}
	got, err := New(acct, "tok", srv.Client()).ListReviewRequested(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != pageSize+1 {
		t.Fatalf("got %d items", len(got))
	}
	if got[0].Ref.String() != "team/app#1" || !got[0].Draft || got[0].Author != "alice" || got[0].Ref.Account != "home" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Draft {
		t.Errorf("second should not be draft")
	}
}

func TestListReviewRequestedHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"token is required"}`)
	}))
	defer srv.Close()
	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "h", APIURL: srv.URL}
	_, err := New(acct, "bad", srv.Client()).ListReviewRequested(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}

func TestGetChangeAndChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/repos/team/app/pulls/4":
			fmt.Fprint(w, `{"number":4,"title":"T","body":"b","state":"closed","merged":false,"draft":true,
				"user":{"login":"alice"},"head":{"ref":"feat","sha":"h1"},"base":{"ref":"main","sha":"tip"},
				"merge_base":"mb","labels":[{"name":"x"}],
				"requested_reviewers":[{"login":"carol"}],"requested_reviewers_teams":[{"name":"devs"}]}`)
		case "/api/v1/repos/team/app/pulls/4/reviews":
			fmt.Fprint(w, `[{"user":{"login":"carol"},"state":"REQUEST_REVIEW"},
				{"user":{"login":"bob"},"state":"REQUEST_CHANGES","commit_id":"h1","submitted_at":"2026-12-01T00:00:00Z"},
				{"user":{"login":"dan"},"state":"APPROVED","dismissed":true,"submitted_at":"2026-12-01T00:00:00Z"}]`)
		case "/api/v1/repos/team/app/commits/h1/status":
			fmt.Fprint(w, `{"statuses":[{"context":"ci / build","status":"success"},{"context":"ci / test","status":"warning"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "h", APIURL: srv.URL + "/api/v1"}
	p := New(acct, "tok", srv.Client())
	ref := forge.ChangeRef{Account: "home", Kind: config.Gitea, Host: "h", Repo: "team/app", Number: 4}
	c, err := p.GetChange(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != forge.StateClosed || !c.Draft || c.BaseSHA != "mb" || c.ChangedFiles != -1 || c.Labels[0] != "x" {
		t.Errorf("change = %+v", c)
	}
	got := map[string]forge.ReviewState{}
	for _, r := range c.Reviewers {
		got[r.Name] = r.State
		if r.Outdated {
			t.Errorf("%s: review on the head commit marked outdated", r.Name)
		}
	}
	want := map[string]forge.ReviewState{"carol": forge.ReviewPending, "devs": forge.ReviewPending, "bob": forge.ReviewChangesRequested, "dan": forge.ReviewDismissed}
	if len(got) != len(want) {
		t.Fatalf("reviewers = %+v", c.Reviewers)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}

	checks, err := p.GetChecks(context.Background(), ref, c.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 || checks[0].Status != forge.CheckSuccess || checks[1].Status != forge.CheckNeutral {
		t.Errorf("checks = %+v", checks)
	}
}

func TestGetDiff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/team/app/pulls/4.diff" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, "diff --git a/x.go b/x.go\nindex 1..2 100644\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n")
	}))
	defer srv.Close()
	p := New(config.Account{Name: "h", Kind: config.Gitea, Host: "h", APIURL: srv.URL + "/api/v1"}, "tok", srv.Client())
	files, err := p.GetDiff(context.Background(), forge.ChangeRef{Repo: "team/app", Number: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path() != "x.go" || files[0].Additions != 1 {
		t.Errorf("files = %+v", files)
	}
}

func TestListThreads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/repos/team/app/pulls/4/reviews":
			fmt.Fprint(w, `[{"id":10,"comments_count":2},{"id":11,"comments_count":1},{"id":12,"comments_count":0}]`)
		case "/api/v1/repos/team/app/pulls/4/reviews/10/comments":
			fmt.Fprint(w, `[{"id":1,"path":"a.go","position":8,"body":"root","user":{"login":"bob"},"created_at":"2026-12-01T00:00:00Z"},
				{"id":2,"path":"a.go","position":0,"original_position":3,"body":"old side","user":{"login":"carol"},"resolver":{"login":"bob"}}]`)
		case "/api/v1/repos/team/app/pulls/4/reviews/11/comments":
			fmt.Fprint(w, `[{"id":3,"path":"a.go","position":8,"body":"reply","user":{"login":"alice"},"created_at":"2026-12-02T00:00:00Z"}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := New(config.Account{Name: "h", Kind: config.Gitea, Host: "h", APIURL: srv.URL + "/api/v1"}, "tok", srv.Client())
	ts, err := p.ListThreads(context.Background(), forge.ChangeRef{Repo: "team/app", Number: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 {
		t.Fatalf("threads = %+v", ts)
	}
	if ts[0].Side != forge.SideOld || ts[0].Line != 3 || !ts[0].Resolved {
		t.Errorf("[0] = %+v", ts[0])
	}
	if ts[1].Line != 8 || len(ts[1].Comments) != 2 || ts[1].Comments[1].Author != "alice" {
		t.Errorf("replies across reviews should join one thread: %+v", ts[1])
	}
}

func TestCloneSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/o/r/pulls/7" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"number":7,"base":{"ref":"main","repo":{"clone_url":"https://git.home.lan/o/r.git"}}}`)
	}))
	defer srv.Close()
	p := New(config.Account{Name: "t", Kind: config.Gitea, APIURL: srv.URL + "/api/v1", Username: "kim"}, "tok", srv.Client())
	src, err := p.CloneSource(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	want := forge.CloneSource{URL: "https://git.home.lan/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main", Username: "kim", Token: "tok"}
	if src != want {
		t.Errorf("src = %+v", src)
	}
}

func TestSubmitReview(t *testing.T) {
	var review map[string]any
	var reply string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/api/v1/repos/o/r/pulls/7/reviews":
			if r.Header.Get("Authorization") != "token tok" {
				t.Error("missing token")
			}
			review = body
			fmt.Fprint(w, `{"id":1}`)
		case "/api/v1/repos/o/r/pulls/7/comments/12/replies":
			reply = body["body"].(string)
			fmt.Fprint(w, `{"id":2}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	p := New(config.Account{Name: "t", Kind: config.Gitea, APIURL: srv.URL + "/api/v1"}, "tok", srv.Client())
	sub := forge.ReviewSubmission{Verdict: forge.VerdictApprove, HeadSHA: "abc", Drafts: []forge.Draft{
		{ID: "d1", Kind: forge.DraftInline, Body: "old", Position: &forge.Position{Path: "a.go", Side: forge.SideOld, Line: 3}},
		{ID: "d2", Kind: forge.DraftInline, Body: "span", Position: &forge.Position{Path: "a.go", Side: forge.SideNew, Line: 9, StartLine: 7, StartSide: forge.SideNew}},
		{ID: "d3", Kind: forge.DraftReply, ThreadID: "12", Body: "yep"},
	}}
	res, err := p.SubmitReview(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7}, sub)
	if err != nil || len(res.Failed) != 0 {
		t.Fatal(err, res)
	}
	if review["event"] != "APPROVED" || review["commit_id"] != "abc" {
		t.Errorf("review = %v", review)
	}
	cs := review["comments"].([]any)
	c0, c1 := cs[0].(map[string]any), cs[1].(map[string]any)
	if c0["old_position"] != float64(3) || c0["new_position"] != nil {
		t.Errorf("old-side comment = %v", c0)
	}
	if c1["new_position"] != float64(9) || !strings.HasPrefix(c1["body"].(string), "**Lines 7–9**") {
		t.Errorf("range comment = %v", c1)
	}
	if reply != "yep" {
		t.Errorf("reply = %q", reply)
	}
}

func TestSetResolved(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := New(config.Account{Name: "t", Kind: config.Gitea, APIURL: srv.URL + "/api/v1"}, "tok", srv.Client())
	ref := forge.ChangeRef{Repo: "o/r", Number: 7}
	var _ forge.ThreadResolver = p
	if err := p.SetResolved(context.Background(), ref, forge.Thread{ID: "12"}, true); err != nil {
		t.Fatal(err)
	}
	if err := p.SetResolved(context.Background(), ref, forge.Thread{ID: "12"}, false); err != nil {
		t.Fatal(err)
	}
	want := "[POST /api/v1/repos/o/r/pulls/comments/12/resolve POST /api/v1/repos/o/r/pulls/comments/12/unresolve]"
	if fmt.Sprint(paths) != want {
		t.Errorf("paths = %v", paths)
	}
}

func TestListComments(t *testing.T) {
	var commentQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/repos/team/app/issues/4/comments":
			commentQueries = append(commentQueries, r.URL.RawQuery)
			fmt.Fprint(w, `[{"id":1,"user":{"login":"bob"},"body":"Nice","created_at":"2026-12-02T00:00:00Z"}]`)
		case "/api/v1/repos/team/app/pulls/4/reviews":
			fmt.Fprint(w, `[
				{"id":5,"user":{"login":"carol"},"state":"REQUEST_REVIEW"},
				{"id":6,"user":{"login":"dan"},"state":"APPROVED","body":"LGTM","submitted_at":"2026-12-03T00:00:00Z"},
				{"id":7,"user":{"login":"erin"},"state":"COMMENT","body":"","submitted_at":"2026-12-01T00:00:00Z"}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := New(config.Account{Name: "home", Kind: config.Gitea, Host: "h", APIURL: srv.URL + "/api/v1"}, "tok", srv.Client())
	got, err := p.ListComments(context.Background(), forge.ChangeRef{Repo: "team/app", Number: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Author != "bob" || got[1].Author != "dan" || got[1].Review != forge.ReviewApproved || got[1].Body != "LGTM" {
		t.Errorf("got %+v", got)
	}
	if len(commentQueries) != 1 {
		t.Errorf("issue comments aren't paginated; fetched %d times", len(commentQueries))
	}
}

func TestListAuthoredIncludesAssigned(t *testing.T) {
	pr := func(n int, updated string) map[string]any {
		return map[string]any{
			"number": n, "title": "PR", "html_url": "https://git.home.lan/team/app/pulls/" + strconv.Itoa(n),
			"user": map[string]any{"login": "me"}, "repository": map[string]any{"full_name": "team/app"},
			"pull_request": map[string]any{}, "updated_at": updated,
		}
	}
	var filters []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("created") == "true":
			filters = append(filters, "created")
			json.NewEncoder(w).Encode([]any{pr(1, "2026-12-01T00:00:00Z"), pr(2, "2026-12-02T00:00:00Z")})
		case q.Get("assigned") == "true":
			filters = append(filters, "assigned")
			json.NewEncoder(w).Encode([]any{pr(2, "2026-12-02T00:00:00Z"), pr(3, "2026-12-03T00:00:00Z")})
		default:
			t.Errorf("query = %v", q)
		}
	}))
	defer srv.Close()

	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "git.home.lan", APIURL: srv.URL + "/api/v1"}
	got, err := New(acct, "tok", srv.Client()).ListAuthored(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Ref.Number != 3 || got[2].Ref.Number != 1 {
		t.Errorf("got %+v", got)
	}
	if len(filters) != 2 {
		t.Errorf("filters = %v", filters)
	}
}
