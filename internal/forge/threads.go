package forge

import (
	"context"
	"slices"
	"time"
)

// Side is which version of a file an inline comment is attached to.
type Side string

// Sides.
const (
	SideOld Side = "old" // the left / base version (removed lines)
	SideNew Side = "new" // the right / head version (added and context lines)
)

// Comment is one comment in a thread or in a change's conversation.
type Comment struct {
	ID        string
	Author    string
	Body      string
	CreatedAt time.Time
	// Review is set on conversation entries that are submitted reviews
	// (the verdict, with the review's summary as Body, which may be empty).
	Review ReviewState
}

// CommentLister is implemented by providers that can list a change's
// conversation: comments not attached to a diff line, and submitted
// reviews, oldest first.
type CommentLister interface {
	ListComments(ctx context.Context, ref ChangeRef) ([]Comment, error)
}

// SortComments orders comments oldest first.
func SortComments(cs []Comment) {
	slices.SortStableFunc(cs, func(a, b Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
}

// Thread is an inline discussion anchored to a line of a file.
type Thread struct {
	ID   string
	Path string
	Side Side
	// Line is the line number on Side. 0 means the anchor no longer maps to
	// the current diff (outdated).
	Line     int
	Resolved bool
	Comments []Comment
}

// Outdated reports whether the thread no longer anchors to a current line.
func (t Thread) Outdated() bool { return t.Line == 0 }

// SortThreads orders threads by path, then line, then first comment time.
func SortThreads(ts []Thread) {
	slices.SortStableFunc(ts, func(a, b Thread) int {
		switch {
		case a.Path != b.Path:
			if a.Path < b.Path {
				return -1
			}
			return 1
		case a.Line != b.Line:
			return a.Line - b.Line
		case len(a.Comments) > 0 && len(b.Comments) > 0:
			return a.Comments[0].CreatedAt.Compare(b.Comments[0].CreatedAt)
		}
		return 0
	})
}

// ViewedSyncer is implemented by forges that track "viewed" files
// server-side (GitHub). Others rely on breview's local state only.
type ViewedSyncer interface {
	// ViewedFiles returns path → viewed for the change's files.
	ViewedFiles(ctx context.Context, ref ChangeRef) (map[string]bool, error)
	SetViewed(ctx context.Context, ref ChangeRef, path string, viewed bool) error
}

// CloneSource describes how to fetch a change with git, for computing
// diffs locally when the forge's API won't return them (too large).
type CloneSource struct {
	// URL is the HTTPS clone URL of the repository the change targets.
	URL string
	// HeadRef is the forge's ref for the change head (works for forks),
	// e.g. refs/pull/7/head or refs/merge-requests/7/head.
	HeadRef string
	// BaseRef is the target branch, e.g. refs/heads/main.
	BaseRef string
	// HeadSHA is the change's current head commit. A clone that already
	// has it skips fetching.
	HeadSHA string
	// Username and Token authenticate over HTTPS (basic auth).
	Username, Token string
}

// Cloner is implemented by providers that can describe a CloneSource.
type Cloner interface {
	CloneSource(ctx context.Context, ref ChangeRef) (CloneSource, error)
}
