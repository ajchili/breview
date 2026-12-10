package diffview

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

type submitProvider struct {
	fakeProvider
	user   string
	got    *forge.ReviewSubmission
	res    forge.SubmitResult
	err    error
	listed *int
}

func (s submitProvider) Account() config.Account {
	return config.Account{Name: "work", Username: s.user}
}

func (s submitProvider) ListThreads(context.Context, forge.ChangeRef) ([]forge.Thread, error) {
	*s.listed++
	return nil, nil
}

func (s submitProvider) SubmitReview(_ context.Context, _ forge.ChangeRef, sub forge.ReviewSubmission) (forge.SubmitResult, error) {
	*s.got = sub
	return s.res, s.err
}

func newSubmitModel(t *testing.T, p submitProvider, store *state.Drafts, author, head string) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref7, Title: "Add thing", Author: author},
		Change:   &forge.Change{HeadSHA: head, BaseSHA: "base", StartSHA: "start"},
		Provider: p, Collapse: config.DefaultCollapse,
		Width: 140, Height: 50, Drafts: store,
		Now: func() time.Time { return t0 },
	})
	return run(m, m.Init())
}

func seedDrafts(t *testing.T, store *state.Drafts, head string, drafts ...forge.Draft) {
	t.Helper()
	if err := store.Save(ref7, state.Pending{HeadSHA: head, Drafts: drafts}); err != nil {
		t.Fatal(err)
	}
}

func TestSubmitPostsAndClearsDrafts(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	seedDrafts(t, store, "h1",
		forge.Draft{ID: "a", Kind: forge.DraftInline, Body: "nit", Position: &forge.Position{Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11}},
		forge.Draft{ID: "b", Kind: forge.DraftReply, ThreadID: "t", Body: "+1"})
	var got forge.ReviewSubmission
	listed := 0
	p := submitProvider{fakeProvider: fakeProvider{files: sampleFiles()}, user: "me", got: &got, listed: &listed,
		res: forge.SubmitResult{Failed: map[string]string{"b": "HTTP 500"}}}
	m := newSubmitModel(t, p, store, "alice", "h1")

	m = run(m.Update(key("S")))
	v := plain(m)
	for _, want := range []string{"Submit review", "2 pending comment(s)", "(•) Comment", "Approve", "Request changes"} {
		if !strings.Contains(v, want) {
			t.Errorf("dialog missing %q", want)
		}
	}
	m = typeKeys(m, "Looks good")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = press(m, "j") // Approve
	m = run(m.Update(key("enter")))

	if got.Verdict != forge.VerdictApprove || got.Body != "Looks good" || len(got.Drafts) != 2 || got.HeadSHA != "h1" || got.BaseSHA != "base" {
		t.Errorf("submitted = %+v", got)
	}
	if m.submit != nil {
		t.Error("dialog should close")
	}
	p2, _ := store.Load(ref7)
	if len(p2.Drafts) != 1 || p2.Drafts[0].ID != "b" || p2.Drafts[0].Error != "HTTP 500" || p2.Body != "" {
		t.Errorf("kept = %+v", p2)
	}
	if !strings.Contains(plain(m), "1 comment(s) failed and were kept as drafts") || !strings.Contains(plain(m), "failed to post: HTTP 500") {
		t.Errorf("partial failure not shown:\n%s", plain(m))
	}
	if listed < 2 {
		t.Error("threads should reload after submitting")
	}
}

func TestSubmitErrorKeepsEverything(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	seedDrafts(t, store, "h1", forge.Draft{ID: "a", Kind: forge.DraftReply, ThreadID: "t", Body: "x"})
	var got forge.ReviewSubmission
	p := submitProvider{fakeProvider: fakeProvider{files: sampleFiles()}, got: &got, listed: new(int), err: errors.New("HTTP 422: bad line")}
	m := newSubmitModel(t, p, store, "alice", "h1")
	m = run(m.Update(key("S")))
	m = typeKeys(m, "summary")
	m = run(m.Update(ctrl('s')))
	if m.submit == nil || !strings.Contains(plain(m), "Not submitted: HTTP 422: bad line") {
		t.Fatalf("error not shown:\n%s", plain(m))
	}
	p2, _ := store.Load(ref7)
	if len(p2.Drafts) != 1 || p2.Body != "summary" {
		t.Errorf("store = %+v", p2)
	}
}

func TestSubmitStaleHeadNeedsConfirm(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	seedDrafts(t, store, "old1234567", forge.Draft{ID: "a", Kind: forge.DraftReply, ThreadID: "t", Body: "x"})
	var got forge.ReviewSubmission
	p := submitProvider{fakeProvider: fakeProvider{files: sampleFiles()}, got: &got, listed: new(int)}
	m := newSubmitModel(t, p, store, "alice", "new7654321")
	m = run(m.Update(key("S")))
	if !strings.Contains(plain(m), "New commits since you started drafting (old1234 → new7654)") {
		t.Fatalf("no stale warning:\n%s", plain(m))
	}
	m = run(m.Update(ctrl('s')))
	if got.Verdict != "" || !strings.Contains(plain(m), "ctrl+s again to submit anyway") {
		t.Fatal("first ctrl+s should only confirm")
	}
	run(m.Update(ctrl('s')))
	if got.HeadSHA != "old1234567" {
		t.Errorf("should submit against the drafting commit, got %q", got.HeadSHA)
	}
}

func TestSubmitAuthorCanOnlyComment(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	var got forge.ReviewSubmission
	p := submitProvider{fakeProvider: fakeProvider{files: sampleFiles()}, user: "Alice", got: &got, listed: new(int)}
	m := newSubmitModel(t, p, store, "alice", "h")
	m = run(m.Update(key("S")))
	v := plain(m)
	if strings.Contains(v, "( ) Approve") || !strings.Contains(v, "aren't available on your own change") {
		t.Errorf("author dialog:\n%s", v)
	}
	// Nothing to say yet.
	m = run(m.Update(ctrl('s')))
	if got.Verdict != "" || !strings.Contains(plain(m), "Write a summary or some comments first") {
		t.Error("empty comment review should be refused")
	}
	// esc keeps the summary as a draft.
	m = typeKeys(m, "later")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if p2, _ := store.Load(ref7); p2.Body != "later" || m.submit != nil {
		t.Errorf("summary not kept: %+v", p2)
	}
}
