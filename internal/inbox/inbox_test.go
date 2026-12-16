package inbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

type fakeProvider struct {
	name    string
	user    string
	items   []forge.ChangeSummary
	mine    []forge.ChangeSummary
	changes map[int64]*forge.Change
	err     error
}

func (f fakeProvider) Account() config.Account {
	return config.Account{Name: f.name, Username: f.user}
}
func (f fakeProvider) ListReviewRequested(context.Context) ([]forge.ChangeSummary, error) {
	return f.items, f.err
}
func (f fakeProvider) GetChange(_ context.Context, ref forge.ChangeRef) (*forge.Change, error) {
	if c, ok := f.changes[ref.Number]; ok {
		return c, nil
	}
	return nil, errors.New("no such change")
}
func (f fakeProvider) GetChecks(context.Context, forge.ChangeRef, string) ([]forge.Check, error) {
	return nil, f.err
}

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func item(acct, repo string, n int64, updated time.Duration) forge.ChangeSummary {
	return forge.ChangeSummary{
		Ref:       forge.ChangeRef{Account: acct, Host: "h", Repo: repo, Number: n},
		Title:     repo,
		UpdatedAt: t0.Add(-updated),
	}
}

func TestFetchIsolatesFailures(t *testing.T) {
	snap := Fetch(context.Background(), []forge.Provider{
		fakeProvider{name: "a", items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}},
		fakeProvider{name: "b", err: errors.New("boom")},
	}, func() time.Time { return t0 })

	if len(snap.Results) != 2 || snap.Results[0].Account != "a" || snap.Results[1].Account != "b" {
		t.Fatalf("results = %+v", snap.Results)
	}
	if len(snap.Results[0].Items) != 1 || !snap.Results[0].FetchedAt.Equal(t0) {
		t.Errorf("a = %+v", snap.Results[0])
	}
	if snap.Results[1].Err != "boom" || !snap.Results[1].FetchedAt.IsZero() {
		t.Errorf("b = %+v", snap.Results[1])
	}
	if errs := snap.Errors(); len(errs) != 1 || errs[0] != "b: boom" {
		t.Errorf("errors = %v", errs)
	}
}

func TestLookupChangeReview(t *testing.T) {
	p := fakeProvider{name: "a", user: "me", changes: map[int64]*forge.Change{
		1: {Reviewers: []forge.Reviewer{{Name: "me", State: forge.ReviewApproved, Outdated: true}}},
		2: {Reviewers: []forge.Reviewer{{Name: "bob", State: forge.ReviewApproved}}},
	}}
	ref := func(n int64) forge.ChangeRef { return forge.ChangeRef{Account: "a", Number: n} }
	ctx := context.Background()
	if r, err := LookupChange(ctx, p, ref(1), false); err != nil || *r.Review != (forge.OwnReview{State: forge.ReviewApproved, Outdated: true}) {
		t.Errorf("1 = %+v, %v", r, err)
	}
	if r, err := LookupChange(ctx, p, ref(2), false); err != nil || r.Review.State != forge.ReviewPending {
		t.Errorf("2 = %+v, %v", r, err)
	}
	if _, err := LookupChange(ctx, p, ref(3), false); err == nil {
		t.Error("want error")
	}
	p.user = ""
	if r, err := LookupChange(ctx, p, ref(1), false); r.Review != nil || err != nil {
		t.Errorf("no username = %+v, %v", r, err)
	}
}

func TestLookupLines(t *testing.T) {
	p := fakeProvider{name: "a", changes: map[int64]*forge.Change{
		1: {Additions: 12, Deletions: 3},
		2: {Additions: -1, Deletions: -1}, // not reported by the forge
	}}
	ref := func(n int64) forge.ChangeRef { return forge.ChangeRef{Account: "a", Number: n} }
	ctx := context.Background()
	if r, err := LookupChange(ctx, p, ref(1), false); err != nil || r.Lines == nil || *r.Lines != (forge.LineStats{Additions: 12, Deletions: 3}) {
		t.Errorf("1 = %+v, %v", r, err)
	}
	if r, err := LookupChange(ctx, p, ref(2), false); err != nil || r.Lines != nil {
		t.Errorf("2 = %+v, %v", r, err)
	}
}

func TestWithLookupAndMergeKeepLines(t *testing.T) {
	orig := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}}}}
	ref := orig.Results[0].Items[0].Ref
	lines := &forge.LineStats{Additions: 5, Deletions: 1}
	got := orig.WithLookup(ref, Lookup{Lines: lines})
	if got.Results[0].Items[0].Lines != lines || orig.Results[0].Items[0].Lines != nil {
		t.Fatalf("got %+v, orig %+v", got.Results[0].Items[0], orig.Results[0].Items[0])
	}
	next := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}}}}
	if m := Merge(got, next).Results[0].Items[0]; m.Lines != lines {
		t.Errorf("lines not carried: %+v", m)
	}
}

type authoredProvider struct{ fakeProvider }

func (f authoredProvider) ListAuthored(context.Context) ([]forge.ChangeSummary, error) {
	return f.mine, f.err
}

func TestFetchListsAuthored(t *testing.T) {
	snap := Fetch(context.Background(), []forge.Provider{
		authoredProvider{fakeProvider{name: "a", items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}, mine: []forge.ChangeSummary{item("a", "o/mine", 7, 0)}}},
		fakeProvider{name: "b", items: []forge.ChangeSummary{item("b", "o/s", 2, 0)}},
	}, func() time.Time { return t0 })
	if got := snap.Items(ListMine, SortUpdated); len(got) != 1 || got[0].Ref.Repo != "o/mine" {
		t.Errorf("mine = %+v", got)
	}
	if got := snap.Items(ListReview, SortUpdated); len(got) != 2 {
		t.Errorf("review = %+v", got)
	}
}

func TestLookupOthersReview(t *testing.T) {
	p := fakeProvider{name: "a", user: "me", changes: map[int64]*forge.Change{
		1: {Reviewers: []forge.Reviewer{
			{Name: "me", State: forge.ReviewChangesRequested},
			{Name: "bob", State: forge.ReviewApproved, Outdated: true},
		}},
		2: {Reviewers: []forge.Reviewer{
			{Name: "bob", State: forge.ReviewApproved},
			{Name: "eve", State: forge.ReviewChangesRequested, Outdated: true},
		}},
		3: {Reviewers: []forge.Reviewer{{Name: "bob", State: forge.ReviewPending}}},
	}}
	ref := func(n int64) forge.ChangeRef { return forge.ChangeRef{Account: "a", Number: n} }
	ctx := context.Background()
	for n, want := range map[int64]forge.OwnReview{
		1: {State: forge.ReviewApproved, Outdated: true}, // own review ignored
		2: {State: forge.ReviewChangesRequested, Outdated: true},
		3: {State: forge.ReviewPending},
	} {
		if r, err := LookupChange(ctx, p, ref(n), true); err != nil || *r.Review != want {
			t.Errorf("%d = %+v, %v; want %+v", n, r, err, want)
		}
	}
}

func TestWithLookupUpdatesAuthored(t *testing.T) {
	orig := Snapshot{Results: []AccountResult{{Account: "a", Authored: []forge.ChangeSummary{item("a", "o/r", 1, 0)}}}}
	got := orig.WithLookup(orig.Results[0].Authored[0].Ref, Lookup{Review: &forge.OwnReview{State: forge.ReviewApproved}})
	if got.Results[0].Authored[0].MyReview == nil || orig.Results[0].Authored[0].MyReview != nil {
		t.Errorf("got %+v", got.Results[0].Authored[0])
	}
}

func TestMergeKeepsAuthoredOnError(t *testing.T) {
	mine := item("a", "o/mine", 1, 0)
	mine.MyReview = &forge.OwnReview{State: forge.ReviewApproved}
	prev := Snapshot{Results: []AccountResult{{Account: "a", Authored: []forge.ChangeSummary{mine}}}}
	if got := Merge(prev, Snapshot{Results: []AccountResult{{Account: "a", Err: "x"}}}); len(got.Results[0].Authored) != 1 {
		t.Errorf("authored dropped on error: %+v", got.Results[0])
	}
	next := Snapshot{Results: []AccountResult{{Account: "a", Authored: []forge.ChangeSummary{item("a", "o/mine", 1, 0)}}}}
	if got := Merge(prev, next).Results[0].Authored; got[0].MyReview == nil {
		t.Errorf("review state not carried: %+v", got)
	}
}

func TestWithLookupCopies(t *testing.T) {
	orig := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}}}}
	ref := orig.Results[0].Items[0].Ref
	got := orig.WithLookup(ref, Lookup{Review: &forge.OwnReview{State: forge.ReviewApproved}})
	if got.Results[0].Items[0].MyReview == nil || orig.Results[0].Items[0].MyReview != nil {
		t.Errorf("got %+v, orig %+v", got.Results[0].Items[0], orig.Results[0].Items[0])
	}
}

func TestMergeKeepsKnownReviews(t *testing.T) {
	approved := item("a", "o/r", 1, 0)
	approved.MyReview = &forge.OwnReview{State: forge.ReviewApproved}
	prev := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{approved}}}}
	next := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{item("a", "o/r", 1, 0), item("a", "o/r", 2, 0)}}}}
	got := Merge(prev, next).Results[0].Items
	if got[0].MyReview == nil || got[0].MyReview.State != forge.ReviewApproved || got[1].MyReview != nil {
		t.Errorf("items = %+v", got)
	}
}

func TestMergeKeepsStaleItemsOnError(t *testing.T) {
	prev := Snapshot{Results: []AccountResult{
		{Account: "a", Items: []forge.ChangeSummary{item("a", "old", 1, 0)}, FetchedAt: t0.Add(-time.Hour)},
		{Account: "gone", Items: []forge.ChangeSummary{item("gone", "x", 1, 0)}},
	}}
	next := Snapshot{Results: []AccountResult{
		{Account: "a", Err: "timeout"},
		{Account: "new", Items: []forge.ChangeSummary{item("new", "n", 2, 0)}, FetchedAt: t0},
	}}
	got := Merge(prev, next)
	if len(got.Results) != 2 {
		t.Fatalf("removed accounts should be dropped: %+v", got.Results)
	}
	a := got.Results[0]
	if a.Err != "timeout" || len(a.Items) != 1 || a.Items[0].Title != "old" || !a.FetchedAt.Equal(t0.Add(-time.Hour)) {
		t.Errorf("a = %+v", a)
	}
	if got.OldestFetch() != t0.Add(-time.Hour) {
		t.Errorf("oldest = %v", got.OldestFetch())
	}
}

func TestItemsSorting(t *testing.T) {
	s := Snapshot{Results: []AccountResult{
		{Account: "b", Items: []forge.ChangeSummary{item("b", "z/z", 1, time.Minute), item("b", "a/a", 5, time.Hour)}},
		{Account: "a", Items: []forge.ChangeSummary{item("a", "a/a", 9, 2*time.Hour)}},
	}}
	refs := func(items []forge.ChangeSummary) []string {
		var out []string
		for _, it := range items {
			out = append(out, it.Ref.String())
		}
		return out
	}
	check := func(mode SortMode, want ...string) {
		t.Helper()
		got := refs(s.Items(ListReview, mode))
		for i := range want {
			if i >= len(got) || got[i] != want[i] {
				t.Errorf("%v: got %v, want %v", mode, got, want)
				return
			}
		}
	}
	check(SortUpdated, "z/z#1", "a/a#5", "a/a#9")
	check(SortRepo, "a/a#9", "a/a#5", "z/z#1")
	check(SortAccount, "a/a#9", "z/z#1", "a/a#5")
	if SortAccount.Next() != SortUpdated {
		t.Error("sort mode should wrap")
	}
}

func TestOldestFetchZeroWhenAnyNeverFetched(t *testing.T) {
	s := Snapshot{Results: []AccountResult{{Account: "a", FetchedAt: t0}, {Account: "b"}}}
	if !s.OldestFetch().IsZero() {
		t.Error("want zero")
	}
}

func TestCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "inbox.json")
	if got := LoadCache(path); len(got.Results) != 0 {
		t.Fatal("missing cache should be empty")
	}
	s := Snapshot{Results: []AccountResult{{Account: "a", Items: []forge.ChangeSummary{item("a", "o/r", 1, 0)}, FetchedAt: t0}}}
	if err := SaveCache(path, s); err != nil {
		t.Fatal(err)
	}
	got := LoadCache(path)
	if len(got.Results) != 1 || got.Results[0].Items[0].Ref.Repo != "o/r" || !got.Results[0].FetchedAt.Equal(t0) {
		t.Fatalf("got %+v", got)
	}

	if err := os.WriteFile(path, []byte(`{"version":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadCache(path); len(got.Results) != 0 {
		t.Error("outdated cache version should be ignored")
	}
}
func (f fakeProvider) GetDiff(context.Context, forge.ChangeRef) ([]diff.File, error) {
	return nil, f.err
}
func (f fakeProvider) ListThreads(context.Context, forge.ChangeRef) ([]forge.Thread, error) {
	return nil, f.err
}
