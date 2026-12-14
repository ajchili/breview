package forge

import (
	"time"
)

// ChangeState is the lifecycle state of a pull/merge request.
type ChangeState string

// Change states.
const (
	StateOpen   ChangeState = "open"
	StateMerged ChangeState = "merged"
	StateClosed ChangeState = "closed"
)

// Change is the full detail of a pull/merge request.
type Change struct {
	ChangeSummary
	Body         string
	State        ChangeState
	SourceBranch string
	TargetBranch string
	// HeadSHA and BaseSHA anchor diffs and inline comments. StartSHA is
	// GitLab's diff start commit (empty elsewhere).
	HeadSHA  string
	BaseSHA  string
	StartSHA string
	Labels   []string
	// Additions, Deletions and ChangedFiles are -1 when the forge doesn't
	// report them.
	Additions    int
	Deletions    int
	ChangedFiles int
	Reviewers    []Reviewer
}

// ReviewState is a reviewer's current verdict.
type ReviewState string

// Review states, normalized across forges.
const (
	ReviewPending          ReviewState = "pending"
	ReviewCommented        ReviewState = "commented"
	ReviewApproved         ReviewState = "approved"
	ReviewChangesRequested ReviewState = "changes_requested"
	ReviewDismissed        ReviewState = "dismissed"
)

// Reviewer is one user (or team) and their review state.
type Reviewer struct {
	Name   string
	Team   bool
	State  ReviewState
	Latest time.Time // time of the review that set State; zero if pending
	// Commit is the head commit the review that set State was given on, if
	// the forge reports it.
	Commit string
	// Outdated is true when commits were pushed after that review.
	Outdated bool
}

// ReviewEvent is one submitted review, used to compute reviewer states.
type ReviewEvent struct {
	User   string
	State  ReviewState
	At     time.Time
	Commit string // head commit reviewed; may be empty
}

// MergeReviewers combines outstanding review requests with submitted reviews
// the way GitHub and Gitea present them:
//   - a user with an outstanding request is pending (a re-request resets them);
//   - otherwise their latest approve / request-changes / dismissal wins;
//   - a comment-only review counts only if they have no decisive review.
//
// Order: requested users first (in request order), then other reviewers in
// order of their first review.
func MergeReviewers(requested []string, requestedTeams []string, events []ReviewEvent) []Reviewer {
	var out []Reviewer
	index := map[string]int{}
	add := func(name string, team bool, st ReviewState) int {
		if i, ok := index[name]; ok {
			return i
		}
		index[name] = len(out)
		out = append(out, Reviewer{Name: name, Team: team, State: st})
		return len(out) - 1
	}
	for _, u := range requested {
		add(u, false, ReviewPending)
	}
	for _, t := range requestedTeams {
		add(t, true, ReviewPending)
	}
	pending := map[string]bool{}
	for _, u := range requested {
		pending[u] = true
	}
	for _, e := range events {
		if e.User == "" {
			continue
		}
		i := add(e.User, false, e.State)
		if pending[e.User] {
			continue
		}
		r := &out[i]
		decisive := e.State != ReviewCommented && e.State != ReviewPending
		rDecisive := r.State != ReviewCommented && r.State != ReviewPending
		if decisive || !rDecisive {
			if !e.At.Before(r.Latest) {
				r.State, r.Latest, r.Commit = e.State, e.At, e.Commit
			}
		}
	}
	return out
}

// MarkOutdated flags reviews given on a commit other than head.
func MarkOutdated(reviewers []Reviewer, head string) {
	for i := range reviewers {
		r := &reviewers[i]
		r.Outdated = head != "" && r.Commit != "" && r.Commit != head && r.State != ReviewPending
	}
}

// OwnReview is the account user's own review of a change.
type OwnReview struct {
	// State is ReviewPending when they haven't reviewed (or were asked to
	// review again).
	State ReviewState `json:"state"`
	// Outdated is true when commits were pushed after their review.
	Outdated bool `json:"outdated,omitempty"`
}

// OwnReviewOf returns user's review among reviewers. A user who isn't listed
// (e.g. only their team was asked) hasn't reviewed. Teams are ignored.
func OwnReviewOf(reviewers []Reviewer, user string) OwnReview {
	for _, r := range reviewers {
		if !r.Team && r.Name == user {
			return OwnReview{State: r.State, Outdated: r.Outdated}
		}
	}
	return OwnReview{State: ReviewPending}
}

// OthersReviewOf sums up how others reviewed the user's own change: changes
// requested if anyone requested them, else approved if anyone approved,
// else commented, else pending. It's outdated when every review that
// decided that state predates the latest push.
func OthersReviewOf(reviewers []Reviewer, user string) OwnReview {
	best := OwnReview{State: ReviewPending}
	rank := map[ReviewState]int{ReviewChangesRequested: 3, ReviewApproved: 2, ReviewCommented: 1}
	for _, r := range reviewers {
		if r.Name == user && !r.Team {
			continue
		}
		switch {
		case rank[r.State] > rank[best.State]:
			best = OwnReview{State: r.State, Outdated: r.Outdated}
		case r.State == best.State && rank[r.State] > 0:
			best.Outdated = best.Outdated && r.Outdated
		}
	}
	return best
}

// CheckStatus is a CI job's normalized state.
type CheckStatus string

// Check statuses.
const (
	CheckPending   CheckStatus = "pending"
	CheckRunning   CheckStatus = "running"
	CheckSuccess   CheckStatus = "success"
	CheckFailure   CheckStatus = "failure"
	CheckCancelled CheckStatus = "cancelled"
	CheckSkipped   CheckStatus = "skipped"
	CheckNeutral   CheckStatus = "neutral"
)

// Check is one CI job or commit status on the change's head commit.
type Check struct {
	Name        string
	Status      CheckStatus
	Description string
	URL         string
	// Optional is true for jobs that may fail without blocking (GitLab
	// allow_failure).
	Optional bool
}

// CheckCounts tallies checks by status.
func CheckCounts(checks []Check) map[CheckStatus]int {
	out := map[CheckStatus]int{}
	for _, c := range checks {
		out[c.Status]++
	}
	return out
}
