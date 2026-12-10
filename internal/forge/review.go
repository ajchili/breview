package forge

import (
	"context"
	"time"
)

// DraftKind is what a draft comment will become when the review is
// submitted.
type DraftKind string

// Draft kinds.
const (
	DraftInline DraftKind = "inline" // new thread on a diff line or range
	DraftReply  DraftKind = "reply"  // reply to an existing thread
)

// Position anchors an inline comment. A range spans StartLine..Line (on
// StartSide..Side); StartLine 0 means a single line.
type Position struct {
	Path      string `json:"path"`
	Side      Side   `json:"side"`
	Line      int    `json:"line"`
	StartSide Side   `json:"start_side,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
}

// IsRange reports whether the position spans several lines.
func (p Position) IsRange() bool { return p.StartLine > 0 && p.StartLine != p.Line }

// Draft is a comment written locally, posted when the review is submitted.
type Draft struct {
	ID        string    `json:"id"`
	Kind      DraftKind `json:"kind"`
	Position  *Position `json:"position,omitempty"`  // inline
	ThreadID  string    `json:"thread_id,omitempty"` // reply
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	// Error is set when submitting this draft failed; it stays for a retry.
	Error string `json:"error,omitempty"`
}

// Verdict is the outcome a review is submitted with.
type Verdict string

// Verdicts.
const (
	VerdictComment        Verdict = "comment"
	VerdictApprove        Verdict = "approve"
	VerdictRequestChanges Verdict = "request_changes"
)

// ReviewSubmission is a whole review: a summary, the verdict, and the
// drafts, posted together.
type ReviewSubmission struct {
	Body    string
	Verdict Verdict
	Drafts  []Draft
	// The diff the drafts were written against.
	HeadSHA, BaseSHA, StartSHA string
}

// SubmitResult reports drafts that failed to post (by ID → error) when the
// review itself went through. A non-nil error from SubmitReview means
// nothing was posted, or the state is unknown.
type SubmitResult struct {
	Failed map[string]string
}

// ReviewSubmitter is implemented by providers that can post reviews.
type ReviewSubmitter interface {
	SubmitReview(ctx context.Context, ref ChangeRef, sub ReviewSubmission) (SubmitResult, error)
}
