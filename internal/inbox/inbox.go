// Package inbox fetches "review requested" changes across all accounts and
// caches them on disk so the TUI can start instantly.
package inbox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ajchili/breview/internal/forge"
)

// AccountResult is one account's slice of the inbox.
type AccountResult struct {
	Account string                `json:"account"`
	Items   []forge.ChangeSummary `json:"items"`
	// Authored are the user's own open changes.
	Authored []forge.ChangeSummary `json:"authored,omitempty"`
	// FetchedAt is when Items were last fetched successfully. Zero if never.
	FetchedAt time.Time `json:"fetched_at"`
	// Err is the most recent fetch error. Items may still hold older data.
	Err string `json:"err,omitempty"`
}

// Snapshot is the whole inbox at a point in time.
type Snapshot struct {
	Results []AccountResult `json:"results"`
}

// Fetch queries all providers concurrently. Results keep the providers'
// order. A failing account records its error without affecting the others.
func Fetch(ctx context.Context, provs []forge.Provider, now func() time.Time) Snapshot {
	if now == nil {
		now = time.Now
	}
	results := make([]AccountResult, len(provs))
	var wg sync.WaitGroup
	for i, p := range provs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := AccountResult{Account: p.Account().Name}
			items, err := p.ListReviewRequested(ctx)
			var authored []forge.ChangeSummary
			if al, ok := p.(forge.AuthoredLister); ok && err == nil {
				authored, err = al.ListAuthored(ctx)
			}
			if err != nil {
				r.Err = err.Error()
			} else {
				r.Items, r.Authored = items, authored
				r.FetchedAt = now()
			}
			results[i] = r
		}()
	}
	wg.Wait()
	return Snapshot{Results: results}
}

// Lookup is what the inbox learns about a change beyond what the lists
// say. Either field may be nil (unknown).
type Lookup struct {
	Review *forge.OwnReview
	Lines  *forge.LineStats
}

// LookupChange fetches what's shown beside a change: its size (the lists
// don't include it) and the review state. For a change awaiting the user's
// review, that's their own review (the review-requested lists don't say
// whether they already reviewed: GitLab keeps approved MRs in the list, and
// GitHub and Gitea keep PRs requested from the user's team); for the user's
// own change (authored), how others reviewed it. Review is nil when the
// account's username isn't known; Lines when the forge doesn't report them.
func LookupChange(ctx context.Context, p forge.Provider, ref forge.ChangeRef, authored bool) (Lookup, error) {
	c, err := p.GetChange(ctx, ref)
	if err != nil {
		return Lookup{}, err
	}
	var out Lookup
	if c.Additions >= 0 && c.Deletions >= 0 {
		out.Lines = &forge.LineStats{Additions: c.Additions, Deletions: c.Deletions}
	}
	if me := p.Account().Username; me != "" {
		r := forge.OwnReviewOf(c.Reviewers, me)
		if authored {
			r = forge.OthersReviewOf(c.Reviewers, me)
		}
		out.Review = &r
	}
	return out, nil
}

// WithLookup returns a copy of s with what was looked up recorded on ref
// (nil fields leave the old values). s itself is left alone: it may be
// being saved concurrently.
func (s Snapshot) WithLookup(ref forge.ChangeRef, l Lookup) Snapshot {
	set := func(items []forge.ChangeSummary) []forge.ChangeSummary {
		j := slices.IndexFunc(items, func(it forge.ChangeSummary) bool { return it.Ref == ref })
		if j < 0 {
			return items
		}
		items = slices.Clone(items)
		if l.Review != nil {
			items[j].MyReview = l.Review
		}
		if l.Lines != nil {
			items[j].Lines = l.Lines
		}
		return items
	}
	out := Snapshot{Results: slices.Clone(s.Results)}
	for i := range out.Results {
		out.Results[i].Items = set(out.Results[i].Items)
		out.Results[i].Authored = set(out.Results[i].Authored)
	}
	return out
}

// Merge combines a fresh fetch with the previous snapshot. For accounts whose
// fetch failed, the previous items and timestamp are kept (marked with the
// new error), so a flaky host doesn't empty its part of the inbox. Accounts
// absent from next (e.g. removed from config) are dropped.
func Merge(prev, next Snapshot) Snapshot {
	old := map[string]AccountResult{}
	for _, r := range prev.Results {
		old[r.Account] = r
	}
	out := Snapshot{Results: make([]AccountResult, len(next.Results))}
	for i, r := range next.Results {
		o, ok := old[r.Account]
		switch {
		case !ok:
		case r.Err != "":
			r.Items, r.Authored, r.FetchedAt = o.Items, o.Authored, o.FetchedAt
		default:
			// Keep known reviews and sizes until they're looked up again.
			known := map[forge.ChangeRef]forge.ChangeSummary{}
			for _, it := range append(slices.Clone(o.Items), o.Authored...) {
				known[it.Ref] = it
			}
			for _, items := range [][]forge.ChangeSummary{r.Items, r.Authored} {
				for j := range items {
					k := known[items[j].Ref]
					if items[j].MyReview == nil {
						items[j].MyReview = k.MyReview
					}
					if items[j].Lines == nil {
						items[j].Lines = k.Lines
					}
				}
			}
		}
		out.Results[i] = r
	}
	return out
}

// SortMode orders the flattened inbox.
type SortMode int

// Sort modes, cycled in this order by the TUI.
const (
	SortUpdated SortMode = iota
	SortRepo
	SortAccount
)

func (s SortMode) String() string {
	switch s {
	case SortRepo:
		return "repo"
	case SortAccount:
		return "account"
	}
	return "updated"
}

// Next returns the following sort mode, wrapping around.
func (s SortMode) Next() SortMode { return (s + 1) % 3 }

// List picks one of the inbox's lists.
type List int

// Lists, switched between by the TUI.
const (
	ListReview List = iota // waiting for the user's review
	ListMine               // the user's own changes
)

// Items flattens one list of the snapshot, sorted.
func (s Snapshot) Items(list List, mode SortMode) []forge.ChangeSummary {
	var all []forge.ChangeSummary
	for _, r := range s.Results {
		if list == ListMine {
			all = append(all, r.Authored...)
		} else {
			all = append(all, r.Items...)
		}
	}
	byUpdated := func(a, b forge.ChangeSummary) int { return b.UpdatedAt.Compare(a.UpdatedAt) }
	slices.SortStableFunc(all, func(a, b forge.ChangeSummary) int {
		switch mode {
		case SortRepo:
			return cmp.Or(cmp.Compare(a.Ref.RepoKey(), b.Ref.RepoKey()), cmp.Compare(b.Ref.Number, a.Ref.Number))
		case SortAccount:
			return cmp.Or(cmp.Compare(a.Ref.Account, b.Ref.Account), byUpdated(a, b))
		}
		return byUpdated(a, b)
	})
	return all
}

// Errors returns "account: error" for each failing account.
func (s Snapshot) Errors() []string {
	var out []string
	for _, r := range s.Results {
		if r.Err != "" {
			out = append(out, r.Account+": "+r.Err)
		}
	}
	return out
}

// OldestFetch returns the earliest successful fetch time across accounts, or
// zero if any account has never been fetched.
func (s Snapshot) OldestFetch() time.Time {
	var oldest time.Time
	for i, r := range s.Results {
		if r.FetchedAt.IsZero() {
			return time.Time{}
		}
		if i == 0 || r.FetchedAt.Before(oldest) {
			oldest = r.FetchedAt
		}
	}
	return oldest
}

// DefaultCachePath returns $XDG_CACHE_HOME/breview/inbox.json, falling back
// to ~/.cache/breview/inbox.json.
func DefaultCachePath() (string, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "breview", "inbox.json"), nil
}

const cacheVersion = 2 // 2: MyReview became an object

type cacheFile struct {
	Version  int      `json:"version"`
	Snapshot Snapshot `json:"snapshot"`
}

// LoadCache reads the cached snapshot. A missing, unreadable or outdated
// cache yields an empty snapshot and no error; the cache is disposable.
func LoadCache(path string) Snapshot {
	data, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}
	}
	var f cacheFile
	if json.Unmarshal(data, &f) != nil || f.Version != cacheVersion {
		return Snapshot{}
	}
	return f.Snapshot
}

// SaveCache writes the snapshot atomically.
func SaveCache(path string, s Snapshot) error {
	data, err := json.Marshal(cacheFile{Version: cacheVersion, Snapshot: s})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create cache dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".inbox-*.json")
	if err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}
