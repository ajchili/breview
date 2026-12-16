package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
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
		case "/api/v4/projects/group%2Fproj/merge_requests/12/versions":
			fmt.Fprint(w, `[{"id":2,"created_at":"2026-12-05T00:00:00Z"},{"id":1,"created_at":"2026-12-01T00:00:00Z"}]`)
		case "/api/v4/projects/group%2Fproj/merge_requests/12/notes":
			if r.URL.Query().Get("sort") != "desc" {
				t.Errorf("notes query = %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `[
				{"system":true,"body":"approved this merge request","author":{"username":"erin"},"created_at":"2026-12-06T00:00:00Z"},
				{"system":false,"body":"approved this merge request","author":{"username":"bob"},"created_at":"2026-12-06T00:00:00Z"},
				{"system":true,"body":"requested changes","author":{"username":"bob"},"created_at":"2026-12-02T00:00:00Z"}]`)
		case "/api/graphql":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"path":"group/proj"`) || !strings.Contains(string(body), `"iid":"12"`) {
				t.Errorf("graphql body = %s", body)
			}
			fmt.Fprint(w, `{"data":{"project":{"mergeRequest":{"diffStatsSummary":{"additions":120,"deletions":7,"fileCount":5}}}}}`)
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
	if c.State != forge.StateMerged || c.StartSHA != "s1" || c.BaseSHA != "b1" || c.ChangedFiles != 5 || c.Additions != 120 || c.Deletions != 7 || c.Author != "alice" {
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
	// bob requested changes before the latest push; erin approved after it.
	for i, outdated := range []bool{true, false, false, false} {
		if c.Reviewers[i].Outdated != outdated {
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

func TestGetDiff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/g%2Fp/merge_requests/3/diffs" {
			t.Errorf("path = %s", r.URL.EscapedPath())
		}
		fmt.Fprint(w, `[
			{"old_path":"a.go","new_path":"a.go","diff":"@@ -1,2 +1,2 @@\n ctx\n-x\n+y\n"},
			{"old_path":"n.go","new_path":"n.go","new_file":true,"diff":"@@ -0,0 +1 @@\n+hi\n"},
			{"old_path":"huge.sql","new_path":"huge.sql","too_large":true,"diff":""},
			{"old_path":"i.png","new_path":"i.png","diff":"Binary files a/i.png and b/i.png differ\n"}]`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitLab, Host: "gl", APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	files, err := p.GetDiff(context.Background(), forge.ChangeRef{Repo: "g/p", Number: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 || files[0].Additions != 1 || files[0].Deletions != 1 || files[1].Status != diff.Added ||
		!files[2].Unavailable || !files[3].Binary {
		t.Errorf("files = %+v", files)
	}
}

func TestListThreads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/g%2Fp/merge_requests/3/discussions" {
			t.Errorf("path = %s", r.URL.EscapedPath())
		}
		fmt.Fprint(w, `[
			{"id":"d1","notes":[
				{"id":1,"type":"DiffNote","body":"root","author":{"username":"bob"},"resolvable":true,"resolved":true,
				 "position":{"new_path":"a.go","old_path":"a.go","new_line":12}},
				{"id":2,"type":"DiffNote","body":"reply","author":{"username":"alice"}}]},
			{"id":"d2","notes":[{"id":3,"type":"DiffNote","body":"removed line","author":{"username":"carol"},
				 "position":{"new_path":"a.go","old_path":"a.go","old_line":5}}]},
			{"id":"d3","notes":[{"id":4,"body":"general comment","author":{"username":"dave"}}]},
			{"id":"d4","notes":[{"id":5,"system":true,"body":"changed the description"}]}]`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "g", Kind: config.GitLab, Host: "gl", APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	ts, err := p.ListThreads(context.Background(), forge.ChangeRef{Repo: "g/p", Number: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 {
		t.Fatalf("only diff discussions should be returned: %+v", ts)
	}
	if ts[0].Side != forge.SideOld || ts[0].Line != 5 {
		t.Errorf("[0] = %+v", ts[0])
	}
	if ts[1].Line != 12 || !ts[1].Resolved || len(ts[1].Comments) != 2 {
		t.Errorf("[1] = %+v", ts[1])
	}
}

func TestCloneSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/grp%2Fapp/merge_requests/7":
			fmt.Fprint(w, `{"iid":7,"target_branch":"develop"}`)
		case "/api/v4/projects/grp%2Fapp":
			fmt.Fprint(w, `{"id":1,"http_url_to_repo":"https://gitlab.example/grp/app.git"}`)
		default:
			t.Errorf("path = %s", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := New(config.Account{Name: "l", Kind: config.GitLab, APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	src, err := p.CloneSource(context.Background(), forge.ChangeRef{Repo: "grp/app", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	want := forge.CloneSource{URL: "https://gitlab.example/grp/app.git", HeadRef: "refs/merge-requests/7/head", BaseRef: "refs/heads/develop", Username: "oauth2", Token: "tok"}
	if src != want {
		t.Errorf("src = %+v", src)
	}
}

func TestSubmitReview(t *testing.T) {
	var notes []map[string]any
	var publish map[string]any
	approved, deleted := false, 0
	failOn := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		p := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodPost && p == "/api/v4/projects/grp%2Fapp/merge_requests/7/draft_notes":
			if failOn != "" && body["note"] == failOn {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"message":"line_code invalid"}`)
				return
			}
			notes = append(notes, body)
			fmt.Fprintf(w, `{"id":%d}`, len(notes))
		case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/v4/projects/grp%2Fapp/merge_requests/7/draft_notes/"):
			deleted++
			w.WriteHeader(http.StatusNoContent)
		case p == "/api/v4/projects/grp%2Fapp/merge_requests/7/draft_notes/bulk_publish":
			publish = body
			w.WriteHeader(http.StatusNoContent)
		case p == "/api/v4/projects/grp%2Fapp/merge_requests/7/approve":
			approved = body["sha"] == "h"
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, p)
		}
	}))
	defer srv.Close()
	p, err := New(config.Account{Name: "l", Kind: config.GitLab, APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ref := forge.ChangeRef{Repo: "grp/app", Number: 7}
	sub := forge.ReviewSubmission{Body: "summary", Verdict: forge.VerdictApprove, HeadSHA: "h", BaseSHA: "b", StartSHA: "s", Drafts: []forge.Draft{
		{ID: "d1", Kind: forge.DraftInline, Body: "ctx", Position: &forge.Position{Path: "a.go", OldPath: "a.go", Side: forge.SideNew, Line: 5, OldLine: 4}},
		{ID: "d2", Kind: forge.DraftReply, ThreadID: "disc1", Body: "reply"},
	}}
	res, err := p.SubmitReview(context.Background(), ref, sub)
	if err != nil || res.VerdictError != "" {
		t.Fatal(err, res)
	}
	if len(notes) != 3 || notes[2]["note"] != "summary" || notes[1]["in_reply_to_discussion_id"] != "disc1" {
		t.Fatalf("notes = %v", notes)
	}
	pos := notes[0]["position"].(map[string]any)
	if pos["new_line"] != float64(5) || pos["old_line"] != float64(4) || pos["head_sha"] != "h" || pos["base_sha"] != "b" || pos["start_sha"] != "s" {
		t.Errorf("position = %v", pos)
	}
	if publish == nil || publish["reviewer_state"] != nil || !approved {
		t.Errorf("publish = %v approved = %v", publish, approved)
	}

	// Request changes sets the reviewer state.
	notes, publish = nil, nil
	sub.Verdict = forge.VerdictRequestChanges
	if _, err := p.SubmitReview(context.Background(), ref, sub); err != nil {
		t.Fatal(err)
	}
	if publish["reviewer_state"] != "requested_changes" {
		t.Errorf("publish = %v", publish)
	}

	// A failing draft note rolls back the ones already created.
	notes, deleted, failOn = nil, 0, "reply"
	if _, err := p.SubmitReview(context.Background(), ref, sub); err == nil || !strings.Contains(err.Error(), "line_code") {
		t.Errorf("err = %v", err)
	}
	if deleted != 1 {
		t.Errorf("deleted = %d, want the 1 created note rolled back", deleted)
	}
}

func TestGitLabSuggestions(t *testing.T) {
	body := "try:\n```suggestion\na\nb\n```\n"
	rng := &forge.Position{Side: forge.SideNew, Line: 9, StartSide: forge.SideNew, StartLine: 7}
	if got := gitlabSuggestions(body, rng); !strings.Contains(got, "```suggestion:-2+0\na") {
		t.Errorf("range = %q", got)
	}
	single := &forge.Position{Side: forge.SideNew, Line: 9}
	if got := gitlabSuggestions(body, single); got != body {
		t.Errorf("single line should be unchanged: %q", got)
	}
}

func TestSetResolved(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = fmt.Sprintf("%s %s %v", r.Method, r.URL.EscapedPath(), body["resolved"])
		fmt.Fprint(w, `{"id":"abc"}`)
	}))
	defer srv.Close()
	p, _ := New(config.Account{Name: "l", Kind: config.GitLab, APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	var _ forge.ThreadResolver = p
	if err := p.SetResolved(context.Background(), forge.ChangeRef{Repo: "grp/app", Number: 7}, forge.Thread{ID: "abc"}, true); err != nil {
		t.Fatal(err)
	}
	if got != "PUT /api/v4/projects/grp%2Fapp/merge_requests/7/discussions/abc true" {
		t.Errorf("got %q", got)
	}
}

type countingSource struct{ n *int }

func (c countingSource) Token() (*oauth2.Token, error) {
	*c.n++
	return &oauth2.Token{AccessToken: fmt.Sprintf("t%d", *c.n)}, nil
}

func TestTokenSourceSendsBearer(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization")+"|"+r.Header.Get("PRIVATE-TOKEN"))
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/grp%2Fapp/merge_requests/7":
			fmt.Fprint(w, `{"iid":7,"target_branch":"develop"}`)
		default:
			fmt.Fprint(w, `{"id":1,"http_url_to_repo":"https://gitlab.example/grp/app.git"}`)
		}
	}))
	defer srv.Close()
	n := 0
	p, err := NewWithTokenSource(config.Account{Name: "l", Kind: config.GitLab, APIURL: srv.URL + "/api/v4"}, countingSource{&n}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	src, err := p.CloneSource(context.Background(), forge.ChangeRef{Repo: "grp/app", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	// Each use asks the source, so renewed tokens are picked up.
	if len(auths) != 2 || auths[0] != "Bearer t1|" || auths[1] != "Bearer t2|" || src.Token != "t3" {
		t.Errorf("auths = %q, clone token %q", auths, src.Token)
	}
}

func TestListComments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fproj/merge_requests/12/notes" {
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `[
			{"id":1,"body":"General question","author":{"username":"bob"},"system":false,"created_at":"2026-12-01T00:00:00Z"},
			{"id":2,"body":"On a line","author":{"username":"bob"},"system":false,"type":"DiffNote","position":{"new_line":3},"created_at":"2026-12-02T00:00:00Z"},
			{"id":3,"body":"added 1 commit","author":{"username":"alice"},"system":true,"created_at":"2026-12-03T00:00:00Z"},
			{"id":4,"body":"approved this merge request","author":{"username":"carol"},"system":true,"created_at":"2026-12-04T00:00:00Z"}]`)
	}))
	defer srv.Close()
	p, err := New(config.Account{Name: "gl", Kind: config.GitLab, Host: "gl", APIURL: srv.URL + "/api/v4", Username: "me"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListComments(context.Background(), forge.ChangeRef{Repo: "group/proj", Number: 12})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Body != "General question" || got[1].Author != "carol" || got[1].Review != forge.ReviewApproved || got[1].Body != "" {
		t.Errorf("got %+v", got)
	}
}

func TestListAuthoredIncludesAssigned(t *testing.T) {
	mr := func(n int, updated string) string {
		return fmt.Sprintf(`{"iid":%d,"title":"MR","web_url":"https://gl.example/team/app/-/merge_requests/%d",
			"author":{"username":"me"},"updated_at":"%s"}`, n, n, updated)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v4/merge_requests" || q.Get("state") != "opened" {
			t.Errorf("unexpected %s %v", r.URL.Path, q)
		}
		switch q.Get("scope") {
		case "created_by_me":
			fmt.Fprintf(w, `[%s,%s]`, mr(1, "2026-12-01T00:00:00Z"), mr(2, "2026-12-02T00:00:00Z"))
		case "assigned_to_me":
			fmt.Fprintf(w, `[%s,%s]`, mr(2, "2026-12-02T00:00:00Z"), mr(3, "2026-12-03T00:00:00Z"))
		default:
			t.Errorf("scope = %q", q.Get("scope"))
		}
	}))
	defer srv.Close()

	p, err := New(config.Account{Name: "gl", Kind: config.GitLab, Host: "gl.example", APIURL: srv.URL + "/api/v4"}, "tok", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListAuthored(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Ref.Number != 3 || got[2].Ref.Number != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestGetChangeWithoutGraphQLStats(t *testing.T) {
	for name, graphql := range map[string]func(http.ResponseWriter){
		"http error": func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"graphql errors": func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"errors":[{"message":"Field 'diffStatsSummary' doesn't exist"}]}`)
		},
		"no such MR": func(w http.ResponseWriter) { fmt.Fprint(w, `{"data":{"project":null}}`) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.EscapedPath() {
				case "/api/v4/projects/group%2Fproj/merge_requests/12":
					fmt.Fprint(w, `{"iid":12,"changes_count":"1000+","diff_refs":{"head_sha":"h1"},"web_url":"https://gl/group/proj/-/merge_requests/12"}`)
				case "/api/graphql":
					graphql(w)
				case "/api/v4/projects/group%2Fproj/merge_requests/12/approvals":
					fmt.Fprint(w, `{}`)
				default:
					fmt.Fprint(w, `[]`)
				}
			}))
			defer srv.Close()
			p, err := New(config.Account{Name: "gl", Kind: config.GitLab, Host: "gl", APIURL: srv.URL + "/api/v4", Username: "me"}, "tok", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			c, err := p.GetChange(context.Background(), forge.ChangeRef{Account: "gl", Kind: config.GitLab, Repo: "group/proj", Number: 12})
			if err != nil {
				t.Fatal(err)
			}
			if c.Additions != -1 || c.Deletions != -1 || c.ChangedFiles != -1 {
				t.Errorf("want unknown counts, got +%d −%d in %d", c.Additions, c.Deletions, c.ChangedFiles)
			}
		})
	}
}
