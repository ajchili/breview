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
	name  string
	items []forge.ChangeSummary
	err   error
}

func (f fakeProvider) Account() config.Account { return config.Account{Name: f.name} }
func (f fakeProvider) ListReviewRequested(context.Context) ([]forge.ChangeSummary, error) {
	return f.items, f.err
}
func (f fakeProvider) GetChange(context.Context, forge.ChangeRef) (*forge.Change, error) {
	return nil, f.err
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
		got := refs(s.Items(mode))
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
