package forge

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
)

// ChangeRef identifies one pull/merge request on one account.
type ChangeRef struct {
	Account string      `json:"account"`
	Kind    config.Kind `json:"kind"`
	Host    string      `json:"host"`
	// Repo is "owner/repo", or the full project path on GitLab
	// ("group/subgroup/project").
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
}

// RepoKey is "<host>/<repo>", the key used for per-repo config.
func (r ChangeRef) RepoKey() string { return r.Host + "/" + r.Repo }

// String renders the forge-native short form: owner/repo#12, or group/proj!12
// on GitLab.
func (r ChangeRef) String() string {
	sep := "#"
	if r.Kind == config.GitLab {
		sep = "!"
	}
	return fmt.Sprintf("%s%s%d", r.Repo, sep, r.Number)
}

// ChangeSummary is a pull/merge request as shown in the inbox.
type ChangeSummary struct {
	Ref       ChangeRef `json:"ref"`
	Title     string    `json:"title"`
	Author    string    `json:"author"`
	URL       string    `json:"url"`
	Draft     bool      `json:"draft,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// MyReview is the account user's own review; nil until the inbox looks
	// it up (ListReviewRequested doesn't set it).
	MyReview *OwnReview `json:"my_review,omitempty"`
	// Lines is the change's size; nil until the inbox looks it up, or if
	// the forge can't report it (e.g. GitLab without GraphQL access).
	Lines *LineStats `json:"lines,omitempty"`
}

// LineStats counts a change's added and deleted lines.
type LineStats struct {
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// Provider is the per-account interface to a forge. It grows with each
// milestone (details, diffs, reviews).
type Provider interface {
	Account() config.Account
	// ListReviewRequested returns open changes where the account's user is a
	// requested reviewer.
	ListReviewRequested(ctx context.Context) ([]ChangeSummary, error)
	// GetChange returns full details, including reviewers and their states.
	GetChange(ctx context.Context, ref ChangeRef) (*Change, error)
	// GetChecks returns CI results for the change's head commit.
	GetChecks(ctx context.Context, ref ChangeRef, headSHA string) ([]Check, error)
	// GetDiff returns the change's files with their hunks.
	GetDiff(ctx context.Context, ref ChangeRef) ([]diff.File, error)
	// ListThreads returns inline (diff) discussion threads.
	ListThreads(ctx context.Context, ref ChangeRef) ([]Thread, error)
}

// AuthoredLister is implemented by providers that can list the account
// user's own open changes: opened by them (including by an agent using
// their login) or assigned to them (as agents that open PRs under their
// own name do, e.g. Copilot).
type AuthoredLister interface {
	ListAuthored(ctx context.Context) ([]ChangeSummary, error)
}

// MergeLists combines change lists, dropping repeats and sorting by most
// recently updated.
func MergeLists(lists ...[]ChangeSummary) []ChangeSummary {
	seen := map[ChangeRef]bool{}
	var out []ChangeSummary
	for _, l := range lists {
		for _, c := range l {
			if !seen[c.Ref] {
				seen[c.Ref] = true
				out = append(out, c)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b ChangeSummary) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if len(out) > MaxInboxItems {
		out = out[:MaxInboxItems]
	}
	return out
}

// MaxInboxItems caps how many changes one account contributes to the inbox.
const MaxInboxItems = 300

// Failed returns a Provider whose every call fails with err. It lets an
// account with, say, a missing token show its error in the inbox instead of
// blocking the others.
func Failed(acct config.Account, err error) Provider { return failed{acct, err} }

type failed struct {
	acct config.Account
	err  error
}

func (f failed) Account() config.Account { return f.acct }
func (f failed) ListReviewRequested(context.Context) ([]ChangeSummary, error) {
	return nil, f.err
}
func (f failed) GetChange(context.Context, ChangeRef) (*Change, error) { return nil, f.err }
func (f failed) GetChecks(context.Context, ChangeRef, string) ([]Check, error) {
	return nil, f.err
}
func (f failed) GetDiff(context.Context, ChangeRef) ([]diff.File, error)  { return nil, f.err }
func (f failed) ListThreads(context.Context, ChangeRef) ([]Thread, error) { return nil, f.err }
