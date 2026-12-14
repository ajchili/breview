package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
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

func TestGetChangeAndChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/pulls/7":
			fmt.Fprint(w, `{"number":7,"title":"T","body":"# Hi","state":"open","merged":false,"draft":false,
				"user":{"login":"alice"},"html_url":"https://ghe/o/r/pull/7",
				"head":{"ref":"feat","sha":"h1"},"base":{"ref":"main","sha":"b1"},
				"labels":[{"name":"bug"}],"additions":10,"deletions":2,"changed_files":3,
				"requested_reviewers":[{"login":"carol"}],"requested_teams":[{"slug":"core"}]}`)
		case "/api/v3/repos/o/r/pulls/7/reviews":
			fmt.Fprint(w, `[{"user":{"login":"bob"},"state":"APPROVED","commit_id":"h0","submitted_at":"2026-12-01T00:00:00Z"},
				{"user":{"login":"me"},"state":"PENDING"}]`)
		case "/api/v3/repos/o/r/commits/h1/check-runs":
			fmt.Fprint(w, `{"total_count":3,"check_runs":[
				{"name":"build","status":"completed","conclusion":"success","html_url":"u1"},
				{"name":"test","status":"completed","conclusion":"failure","output":{"title":"2 failed"}},
				{"name":"lint","status":"in_progress"}]}`)
		case "/api/v3/repos/o/r/commits/h1/status":
			fmt.Fprint(w, `{"state":"pending","statuses":[{"context":"ci/legacy","state":"error","description":"boom"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	acct := config.Account{Name: "ghe", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}
	p, err := New(acct, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ref := forge.ChangeRef{Account: "ghe", Kind: config.GitHub, Host: "ghe", Repo: "o/r", Number: 7}
	c, err := p.GetChange(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if c.Body != "# Hi" || c.State != forge.StateOpen || c.SourceBranch != "feat" || c.HeadSHA != "h1" ||
		c.Additions != 10 || c.ChangedFiles != 3 || len(c.Labels) != 1 {
		t.Errorf("change = %+v", c)
	}
	if len(c.Reviewers) != 3 || c.Reviewers[0].Name != "carol" || !c.Reviewers[1].Team ||
		c.Reviewers[2].Name != "bob" || c.Reviewers[2].State != forge.ReviewApproved || !c.Reviewers[2].Outdated {
		t.Errorf("reviewers = %+v", c.Reviewers)
	}

	checks, err := p.GetChecks(context.Background(), ref, c.HeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]forge.CheckStatus{"build": forge.CheckSuccess, "test": forge.CheckFailure, "lint": forge.CheckRunning, "ci/legacy": forge.CheckFailure}
	if len(checks) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	for _, ch := range checks {
		if want[ch.Name] != ch.Status {
			t.Errorf("%s = %s, want %s", ch.Name, ch.Status, want[ch.Name])
		}
	}
}

func TestGetDiff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/repos/o/r/pulls/7/files" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `[
			{"filename":"a.go","status":"modified","additions":1,"deletions":1,"patch":"@@ -1 +1 @@\n-x\n+y"},
			{"filename":"new/b.go","previous_filename":"old/b.go","status":"renamed","additions":0,"deletions":0},
			{"filename":"big.json","status":"modified","additions":5000,"deletions":10},
			{"filename":"gone.txt","status":"removed","additions":0,"deletions":2,"patch":"@@ -1,2 +0,0 @@\n-a\n-b"}]`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}, "tok", srv.Client())
	files, err := p.GetDiff(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Fatalf("files = %+v", files)
	}
	if len(files[0].Hunks) != 1 || files[0].Hunks[0].Lines[1].Text != "y" {
		t.Errorf("a.go = %+v", files[0])
	}
	if files[1].Status != diff.Renamed || files[1].OldPath != "old/b.go" || files[1].Unavailable {
		t.Errorf("rename = %+v", files[1])
	}
	if !files[2].Unavailable || files[2].Additions != 5000 {
		t.Errorf("big = %+v", files[2])
	}
	if files[3].Status != diff.Deleted || files[3].Path() != "gone.txt" {
		t.Errorf("deleted = %+v", files[3])
	}
}

func TestListThreads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/graphql" {
			fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{
				"nodes":[{"isResolved":true,"comments":{"nodes":[{"databaseId":3}]}},
				         {"isResolved":false,"comments":{"nodes":[{"databaseId":1}]}}],
				"pageInfo":{"hasNextPage":false}}}}}}`)
			return
		}
		if r.URL.Path != "/api/v3/repos/o/r/pulls/7/comments" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `[
			{"id":1,"path":"a.go","line":10,"side":"RIGHT","body":"root","user":{"login":"bob"},"created_at":"2026-12-01T00:00:00Z"},
			{"id":2,"in_reply_to_id":1,"path":"a.go","line":10,"side":"RIGHT","body":"reply","user":{"login":"alice"},"created_at":"2026-12-02T00:00:00Z"},
			{"id":3,"path":"a.go","line":4,"side":"LEFT","body":"old side","user":{"login":"carol"}},
			{"id":4,"path":"b.go","line":null,"original_line":7,"side":"RIGHT","body":"outdated","user":{"login":"dave"}}]`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}, "tok", srv.Client())
	ts, err := p.ListThreads(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 3 {
		t.Fatalf("threads = %+v", ts)
	}
	// Sorted by path then line.
	if ts[0].Line != 4 || ts[0].Side != forge.SideOld || !ts[0].Resolved {
		t.Errorf("[0] = %+v", ts[0])
	}
	if ts[1].Line != 10 || ts[1].Resolved || len(ts[1].Comments) != 2 || ts[1].Comments[1].Body != "reply" {
		t.Errorf("[1] = %+v", ts[1])
	}
	if ts[2].Path != "b.go" || !ts[2].Outdated() {
		t.Errorf("[2] = %+v", ts[2])
	}
}

func TestViewedSync(t *testing.T) {
	var mutations []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(body.Query, "mutation"):
			mutations = append(mutations, fmt.Sprintf("%s %v %v", strings.Fields(body.Query)[5], body.Variables["id"], body.Variables["path"]))
			fmt.Fprint(w, `{"data":{}}`)
		case body.Variables["after"] == nil:
			fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"id":"PR_1","files":{
				"nodes":[{"path":"a.go","viewerViewedState":"VIEWED"},{"path":"b.go","viewerViewedState":"DISMISSED"}],
				"pageInfo":{"hasNextPage":true,"endCursor":"c1"}}}}}}`)
		default:
			fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"id":"PR_1","files":{
				"nodes":[{"path":"c.go","viewerViewedState":"VIEWED"}],
				"pageInfo":{"hasNextPage":false}}}}}}`)
		}
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	ref := forge.ChangeRef{Repo: "o/r", Number: 7}
	var _ forge.ViewedSyncer = p

	viewed, err := p.ViewedFiles(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if !viewed["a.go"] || viewed["b.go"] || !viewed["c.go"] {
		t.Errorf("viewed = %v", viewed)
	}
	if err := p.SetViewed(context.Background(), ref, "b.go", true); err != nil {
		t.Fatal(err)
	}
	if err := p.SetViewed(context.Background(), ref, "a.go", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"markFileAsViewed(input: PR_1 b.go", "unmarkFileAsViewed(input: PR_1 a.go"}
	if fmt.Sprint(mutations) != fmt.Sprint(want) {
		t.Errorf("mutations = %q", mutations)
	}
}

func TestGraphQLErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"errors":[{"message":"Resource not accessible"}]}`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	_, err := p.ViewedFiles(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err == nil || !strings.Contains(err.Error(), "Resource not accessible") {
		t.Errorf("err = %v", err)
	}
}

func TestCloneSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"number":7,"base":{"ref":"main","repo":{"clone_url":"https://github.com/o/r.git"}}}`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	var _ forge.Cloner = p
	src, err := p.CloneSource(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	want := forge.CloneSource{URL: "https://github.com/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main", Username: "x-access-token", Token: "tok"}
	if src != want {
		t.Errorf("src = %+v", src)
	}
}

func TestSubmitReview(t *testing.T) {
	var review map[string]any
	var replies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/repos/o/r/pulls/7/reviews":
			review = body
			fmt.Fprint(w, `{"id":1}`)
		case "/repos/o/r/pulls/7/comments": // go-github replies via in_reply_to
			if body["in_reply_to"] == float64(66) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if body["in_reply_to"] == float64(55) {
				replies = append(replies, body["body"].(string))
			}
			fmt.Fprint(w, `{"id":2}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	var _ forge.ReviewSubmitter = p
	sub := forge.ReviewSubmission{Body: "LGTM mostly", Verdict: forge.VerdictRequestChanges, HeadSHA: "abc", Drafts: []forge.Draft{
		{ID: "d1", Kind: forge.DraftInline, Body: "nit", Position: &forge.Position{Path: "a.go", Side: forge.SideOld, Line: 4}},
		{ID: "d2", Kind: forge.DraftInline, Body: "range", Position: &forge.Position{Path: "a.go", Side: forge.SideNew, Line: 9, StartSide: forge.SideNew, StartLine: 7}},
		{ID: "d3", Kind: forge.DraftReply, ThreadID: "55", Body: "agreed"},
		{ID: "d4", Kind: forge.DraftReply, ThreadID: "66", Body: "boom"},
	}}
	res, err := p.SubmitReview(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7}, sub)
	if err != nil {
		t.Fatal(err)
	}
	if review["event"] != "REQUEST_CHANGES" || review["commit_id"] != "abc" || review["body"] != "LGTM mostly" {
		t.Errorf("review = %v", review)
	}
	cs := review["comments"].([]any)
	c0, c1 := cs[0].(map[string]any), cs[1].(map[string]any)
	if c0["side"] != "LEFT" || c0["line"] != float64(4) || c1["start_line"] != float64(7) || c1["side"] != "RIGHT" {
		t.Errorf("comments = %v", cs)
	}
	if fmt.Sprint(replies) != "[agreed]" || len(res.Failed) != 1 || res.Failed["d4"] == "" {
		t.Errorf("replies = %v, failed = %v", replies, res.Failed)
	}
}

func TestSubmitRepliesOnlySkipsEmptyReview(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/reviews") {
			t.Error("an empty COMMENT review would be rejected by GitHub")
		}
		fmt.Fprint(w, `{"id":2}`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	sub := forge.ReviewSubmission{Verdict: forge.VerdictComment, Drafts: []forge.Draft{{ID: "d", Kind: forge.DraftReply, ThreadID: "5", Body: "ok"}}}
	if _, err := p.SubmitReview(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7}, sub); err != nil {
		t.Fatal(err)
	}
}

func TestSetResolved(t *testing.T) {
	var mutation, threadID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasPrefix(body.Query, "mutation") {
			mutation, _ = body.Variables["id"].(string)
			threadID = strings.Fields(body.Query)[3]
			fmt.Fprint(w, `{"data":{}}`)
			return
		}
		fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[
			{"id":"PRRT_a","isResolved":false,"comments":{"nodes":[{"databaseId":10}]}},
			{"id":"PRRT_b","isResolved":false,"comments":{"nodes":[{"databaseId":20}]}}],
			"pageInfo":{"hasNextPage":false}}}}}}`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitHub, APIURL: srv.URL}, "tok", srv.Client())
	var _ forge.ThreadResolver = p
	if err := p.SetResolved(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7}, forge.Thread{ID: "20"}, true); err != nil {
		t.Fatal(err)
	}
	if mutation != "PRRT_b" || !strings.HasPrefix(threadID, "resolveReviewThread") {
		t.Errorf("mutation %q on %q", threadID, mutation)
	}
	if err := p.SetResolved(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7}, forge.Thread{ID: "99"}, true); err == nil {
		t.Error("unknown thread should error")
	}
}

func TestListComments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/issues/7/comments":
			fmt.Fprint(w, `[{"id":1,"user":{"login":"bob"},"body":"Looks good","created_at":"2026-12-02T00:00:00Z"}]`)
		case "/api/v3/repos/o/r/pulls/7/reviews":
			fmt.Fprint(w, `[
				{"id":10,"user":{"login":"carol"},"state":"CHANGES_REQUESTED","body":"Please fix","submitted_at":"2026-12-01T00:00:00Z"},
				{"id":11,"user":{"login":"dan"},"state":"COMMENTED","body":"","submitted_at":"2026-12-03T00:00:00Z"},
				{"id":12,"user":{"login":"erin"},"state":"APPROVED","body":"","submitted_at":"2026-12-04T00:00:00Z"},
				{"id":13,"user":{"login":"me"},"state":"PENDING","body":"draft"}]`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p, err := New(config.Account{Name: "ghe", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListComments(context.Background(), forge.ChangeRef{Repo: "o/r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	// Oldest first; comment-only reviews without a summary and pending
	// drafts are left out.
	want := []struct {
		author string
		review forge.ReviewState
	}{{"carol", forge.ReviewChangesRequested}, {"bob", ""}, {"erin", forge.ReviewApproved}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].Author != w.author || got[i].Review != w.review {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestListAuthoredIncludesAssigned(t *testing.T) {
	var srvURL string
	pr := func(n int, updated string) string {
		return fmt.Sprintf(`{"number":%d,"title":"PR","html_url":"https://ghe/o/r/pull/%d",
			"repository_url":"%s/api/v3/repos/o/r","user":{"login":"me"},"updated_at":"%s"}`, n, n, srvURL, updated)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query().Get("q"); q {
		case authoredQuery:
			fmt.Fprintf(w, `{"items":[%s,%s]}`, pr(1, "2026-12-01T00:00:00Z"), pr(2, "2026-12-02T00:00:00Z"))
		case assignedQuery: // e.g. an agent's PR assigned to the user; #2 repeats
			fmt.Fprintf(w, `{"items":[%s,%s]}`, pr(3, "2026-12-03T00:00:00Z"), pr(2, "2026-12-02T00:00:00Z"))
		default:
			t.Errorf("q = %q", q)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	p, err := New(config.Account{Name: "ghe", Kind: config.GitHub, Host: "ghe", APIURL: srv.URL + "/api/v3"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListAuthored(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var nums []int64
	for _, c := range got {
		nums = append(nums, c.Ref.Number)
	}
	if fmt.Sprint(nums) != "[3 2 1]" {
		t.Errorf("numbers = %v, want newest first without repeats", nums)
	}
}
