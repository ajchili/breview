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
}

// ReviewEvent is one submitted review, used to compute reviewer states.
type ReviewEvent struct {
	User  string
	State ReviewState
	At    time.Time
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
				r.State, r.Latest = e.State, e.At
			}
		}
	}
	return out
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
