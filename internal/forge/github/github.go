// Package github implements forge.Provider for GitHub and GitHub Enterprise.
package github

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	gh "github.com/google/go-github/v93/github"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// Provider talks to one GitHub account.
type Provider struct {
	acct   config.Account
	token  string
	client *gh.Client
}

// New creates a provider. httpClient may be nil.
func New(acct config.Account, token string, httpClient *http.Client) (*Provider, error) {
	base := acct.APIBaseURL() + "/"
	opts := []gh.ClientOptionsFunc{gh.WithAuthToken(token), gh.WithURLs(&base, nil)}
	if httpClient != nil {
		opts = append(opts, gh.WithHTTPClient(httpClient))
	}
	c, err := gh.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("github client for %q: %w", acct.Name, err)
	}
	return &Provider{acct: acct, token: token, client: c}, nil
}

// Account returns the account this provider serves.
func (p *Provider) Account() config.Account { return p.acct }

// reviewRequestedQuery matches GitHub's own "Review requests" view, which
// includes requests made to teams the user belongs to.
const reviewRequestedQuery = "is:pr is:open archived:false review-requested:@me"

// authoredQuery and assignedQuery match the user's own open pull
// requests (see forge.AuthoredLister).
const (
	authoredQuery = "is:pr is:open archived:false author:@me"
	assignedQuery = "is:pr is:open archived:false assignee:@me"
)

// ListReviewRequested implements forge.Provider.
func (p *Provider) ListReviewRequested(ctx context.Context) ([]forge.ChangeSummary, error) {
	out, err := p.search(ctx, reviewRequestedQuery)
	if err != nil {
		return nil, fmt.Errorf("search review requests: %w", err)
	}
	return out, nil
}

// ListAuthored implements forge.AuthoredLister.
func (p *Provider) ListAuthored(ctx context.Context) ([]forge.ChangeSummary, error) {
	authored, err := p.search(ctx, authoredQuery)
	if err != nil {
		return nil, fmt.Errorf("search your pull requests: %w", err)
	}
	assigned, err := p.search(ctx, assignedQuery)
	if err != nil {
		return nil, fmt.Errorf("search pull requests assigned to you: %w", err)
	}
	return forge.MergeLists(authored, assigned), nil
}

func (p *Provider) search(ctx context.Context, query string) ([]forge.ChangeSummary, error) {
	opts := &gh.SearchOptions{Sort: "updated", Order: "desc", ListOptions: gh.ListOptions{PerPage: 100}}
	var out []forge.ChangeSummary
	for {
		res, resp, err := p.client.Search.Issues(ctx, query, opts)
		if err != nil {
			return nil, err
		}
		for _, is := range res.Issues {
			repo, err := repoFromURL(is.GetRepositoryURL())
			if err != nil {
				return nil, err
			}
			out = append(out, forge.ChangeSummary{
				Ref: forge.ChangeRef{
					Account: p.acct.Name,
					Kind:    config.GitHub,
					Host:    p.acct.Host,
					Repo:    repo,
					Number:  int64(is.GetNumber()),
				},
				Title:     is.GetTitle(),
				Author:    is.GetUser().GetLogin(),
				URL:       is.GetHTMLURL(),
				Draft:     is.GetDraft(),
				CreatedAt: is.GetCreatedAt().Time,
				UpdatedAt: is.GetUpdatedAt().Time,
			})
		}
		if resp.NextPage == 0 || len(out) >= forge.MaxInboxItems {
			break
		}
		opts.Page = resp.NextPage
	}
	if len(out) > forge.MaxInboxItems {
		out = out[:forge.MaxInboxItems]
	}
	return out, nil
}

// repoFromURL extracts "owner/repo" from an API repository URL such as
// https://api.github.com/repos/owner/repo or https://ghe/api/v3/repos/owner/repo.
func repoFromURL(u string) (string, error) {
	_, after, ok := strings.Cut(u, "/repos/")
	if !ok || strings.Count(after, "/") != 1 {
		return "", fmt.Errorf("unexpected repository URL %q", u)
	}
	return after, nil
}

func splitRepo(repo string) (owner, name string) {
	owner, name, _ = strings.Cut(repo, "/")
	return owner, name
}

// GetChange implements forge.Provider.
func (p *Provider) GetChange(ctx context.Context, ref forge.ChangeRef) (*forge.Change, error) {
	owner, name := splitRepo(ref.Repo)
	pr, _, err := p.client.PullRequests.Get(ctx, owner, name, int(ref.Number))
	if err != nil {
		return nil, fmt.Errorf("get pull request %s: %w", ref, err)
	}

	var events []forge.ReviewEvent
	opts := &gh.ListOptions{PerPage: 100}
	for {
		reviews, resp, err := p.client.PullRequests.ListReviews(ctx, owner, name, int(ref.Number), opts)
		if err != nil {
			return nil, fmt.Errorf("list reviews for %s: %w", ref, err)
		}
		for _, r := range reviews {
			st, ok := reviewState(r.GetState())
			if !ok {
				continue
			}
			events = append(events, forge.ReviewEvent{User: r.GetUser().GetLogin(), State: st, At: r.GetSubmittedAt().Time, Commit: r.GetCommitID()})
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	var users, teams []string
	for _, u := range pr.RequestedReviewers {
		users = append(users, u.GetLogin())
	}
	for _, t := range pr.RequestedTeams {
		teams = append(teams, t.GetSlug())
	}

	c := &forge.Change{
		ChangeSummary: forge.ChangeSummary{
			Ref:       ref,
			Title:     pr.GetTitle(),
			Author:    pr.GetUser().GetLogin(),
			URL:       pr.GetHTMLURL(),
			Draft:     pr.GetDraft(),
			CreatedAt: pr.GetCreatedAt().Time,
			UpdatedAt: pr.GetUpdatedAt().Time,
		},
		Body:         pr.GetBody(),
		State:        forge.StateOpen,
		SourceBranch: pr.GetHead().GetRef(),
		TargetBranch: pr.GetBase().GetRef(),
		HeadSHA:      pr.GetHead().GetSHA(),
		BaseSHA:      pr.GetBase().GetSHA(),
		Additions:    pr.GetAdditions(),
		Deletions:    pr.GetDeletions(),
		ChangedFiles: pr.GetChangedFiles(),
		Reviewers:    forge.MergeReviewers(users, teams, events),
	}
	forge.MarkOutdated(c.Reviewers, c.HeadSHA)
	switch {
	case pr.GetMerged():
		c.State = forge.StateMerged
	case pr.GetState() == "closed":
		c.State = forge.StateClosed
	}
	for _, l := range pr.Labels {
		c.Labels = append(c.Labels, l.GetName())
	}
	return c, nil
}

func reviewState(s string) (forge.ReviewState, bool) {
	switch s {
	case "APPROVED":
		return forge.ReviewApproved, true
	case "CHANGES_REQUESTED":
		return forge.ReviewChangesRequested, true
	case "COMMENTED":
		return forge.ReviewCommented, true
	case "DISMISSED":
		return forge.ReviewDismissed, true
	}
	return "", false // PENDING: the viewer's own unsubmitted review
}

// GetChecks implements forge.Provider. It merges check runs (GitHub Actions
// and apps) with legacy commit statuses.
func (p *Provider) GetChecks(ctx context.Context, ref forge.ChangeRef, headSHA string) ([]forge.Check, error) {
	owner, name := splitRepo(ref.Repo)
	var out []forge.Check

	runOpts := &gh.ListCheckRunsOptions{ListOptions: gh.ListOptions{PerPage: 100}}
	for {
		res, resp, err := p.client.Checks.ListCheckRunsForRef(ctx, owner, name, headSHA, runOpts)
		if err != nil {
			return nil, fmt.Errorf("list check runs: %w", err)
		}
		for _, r := range res.CheckRuns {
			out = append(out, forge.Check{
				Name:        r.GetName(),
				Status:      checkRunStatus(r.GetStatus(), r.GetConclusion()),
				Description: r.GetOutput().GetTitle(),
				URL:         r.GetHTMLURL(),
			})
		}
		if resp.NextPage == 0 {
			break
		}
		runOpts.Page = resp.NextPage
	}

	combined, _, err := p.client.Repositories.GetCombinedStatus(ctx, owner, name, headSHA, &gh.ListOptions{PerPage: 100})
	if err != nil {
		return nil, fmt.Errorf("get commit status: %w", err)
	}
	for _, s := range combined.Statuses {
		out = append(out, forge.Check{
			Name:        s.GetContext(),
			Status:      commitStatus(s.GetState()),
			Description: s.GetDescription(),
			URL:         s.GetTargetURL(),
		})
	}
	return out, nil
}

func checkRunStatus(status, conclusion string) forge.CheckStatus {
	switch status {
	case "queued", "requested", "waiting", "pending":
		return forge.CheckPending
	case "in_progress":
		return forge.CheckRunning
	}
	switch conclusion {
	case "success":
		return forge.CheckSuccess
	case "failure", "timed_out", "action_required", "startup_failure":
		return forge.CheckFailure
	case "cancelled":
		return forge.CheckCancelled
	case "skipped":
		return forge.CheckSkipped
	}
	return forge.CheckNeutral
}

func commitStatus(state string) forge.CheckStatus {
	switch state {
	case "success":
		return forge.CheckSuccess
	case "failure", "error":
		return forge.CheckFailure
	}
	return forge.CheckPending
}

// GetDiff implements forge.Provider using the PR file list. GitHub omits the
// patch for binary and very large files; those come back Unavailable.
func (p *Provider) GetDiff(ctx context.Context, ref forge.ChangeRef) ([]diff.File, error) {
	owner, name := splitRepo(ref.Repo)
	var out []diff.File
	opts := &gh.ListOptions{PerPage: 100}
	for {
		files, resp, err := p.client.PullRequests.ListFiles(ctx, owner, name, int(ref.Number), opts)
		if err != nil {
			return nil, fmt.Errorf("list files for %s: %w", ref, err)
		}
		for _, f := range files {
			df := diff.File{
				OldPath:   f.GetFilename(),
				NewPath:   f.GetFilename(),
				Additions: f.GetAdditions(),
				Deletions: f.GetDeletions(),
			}
			switch f.GetStatus() {
			case "added":
				df.Status = diff.Added
			case "removed":
				df.Status = diff.Deleted
			case "renamed", "copied":
				df.Status, df.OldPath = diff.Renamed, f.GetPreviousFilename()
			default:
				df.Status = diff.Modified
			}
			if f.Patch == nil {
				df.Unavailable = df.Additions+df.Deletions > 0
			} else if df.Hunks, err = diff.ParseHunks(f.GetPatch()); err != nil {
				return nil, fmt.Errorf("%s: %w", df.Path(), err)
			}
			out = append(out, df)
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

// ListThreads implements forge.Provider using PR review comments, grouped by
// their reply root, with resolution state from GraphQL.
func (p *Provider) ListThreads(ctx context.Context, ref forge.ChangeRef) ([]forge.Thread, error) {
	owner, name := splitRepo(ref.Repo)
	var all []*gh.PullRequestComment
	opts := &gh.PullRequestListCommentsOptions{ListOptions: gh.ListOptions{PerPage: 100}}
	for {
		cs, resp, err := p.client.PullRequests.ListComments(ctx, owner, name, int(ref.Number), opts)
		if err != nil {
			return nil, fmt.Errorf("list review comments for %s: %w", ref, err)
		}
		all = append(all, cs...)
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}

	byID := map[int64]*forge.Thread{}
	var order []int64
	for _, c := range all {
		comment := forge.Comment{
			ID:        strconv.FormatInt(c.GetID(), 10),
			Author:    c.GetUser().GetLogin(),
			Body:      c.GetBody(),
			CreatedAt: c.GetCreatedAt().Time,
		}
		if root := c.GetInReplyTo(); root != 0 {
			if t, ok := byID[root]; ok {
				t.Comments = append(t.Comments, comment)
				continue
			}
		}
		t := &forge.Thread{ID: comment.ID, Path: c.GetPath(), Side: forge.SideNew, Line: c.GetLine(), Comments: []forge.Comment{comment}}
		if c.GetSide() == "LEFT" {
			t.Side = forge.SideOld
		}
		byID[c.GetID()] = t
		order = append(order, c.GetID())
	}
	// Resolution state is GraphQL-only. If that call fails (e.g. a token
	// without GraphQL access), threads are still shown, just unresolved.
	resolved, _ := p.resolvedRoots(ctx, ref)
	out := make([]forge.Thread, 0, len(order))
	for _, id := range order {
		t := *byID[id]
		t.Resolved = resolved[id]
		out = append(out, t)
	}
	forge.SortThreads(out)
	return out, nil
}

// CloneSource implements forge.Cloner. refs/pull/N/head lives in the base
// repository, so forks need no extra remote.
func (p *Provider) CloneSource(ctx context.Context, ref forge.ChangeRef) (forge.CloneSource, error) {
	owner, name := splitRepo(ref.Repo)
	pr, _, err := p.client.PullRequests.Get(ctx, owner, name, int(ref.Number))
	if err != nil {
		return forge.CloneSource{}, fmt.Errorf("get pull request %s: %w", ref, err)
	}
	return forge.CloneSource{
		URL:      pr.GetBase().GetRepo().GetCloneURL(),
		HeadRef:  fmt.Sprintf("refs/pull/%d/head", ref.Number),
		BaseRef:  "refs/heads/" + pr.GetBase().GetRef(),
		HeadSHA:  pr.GetHead().GetSHA(),
		Username: "x-access-token",
		Token:    p.token,
	}, nil
}

// SubmitReview implements forge.ReviewSubmitter: one review with the
// inline comments and verdict, then replies (which GitHub doesn't accept
// inside a review) one by one.
func (p *Provider) SubmitReview(ctx context.Context, ref forge.ChangeRef, sub forge.ReviewSubmission) (forge.SubmitResult, error) {
	owner, name := splitRepo(ref.Repo)
	var comments []*gh.DraftReviewComment
	var replies []forge.Draft
	for _, d := range sub.Drafts {
		switch {
		case d.Kind == forge.DraftReply:
			replies = append(replies, d)
		case d.Position != nil:
			pos := d.Position
			c := &gh.DraftReviewComment{Path: new(pos.Path), Body: new(d.Body), Line: new(pos.Line), Side: new(ghSide(pos.Side))}
			if pos.IsRange() {
				c.StartLine, c.StartSide = new(pos.StartLine), new(ghSide(pos.StartSide))
			}
			comments = append(comments, c)
		}
	}
	event := map[forge.Verdict]string{
		forge.VerdictComment:        "COMMENT",
		forge.VerdictApprove:        "APPROVE",
		forge.VerdictRequestChanges: "REQUEST_CHANGES",
	}[sub.Verdict]
	if event == "" {
		return forge.SubmitResult{}, fmt.Errorf("unknown verdict %q", sub.Verdict)
	}
	// A plain comment review with nothing in it is rejected; replies
	// alone don't need one.
	if len(comments) > 0 || strings.TrimSpace(sub.Body) != "" || sub.Verdict != forge.VerdictComment {
		req := &gh.PullRequestReviewRequest{Body: new(sub.Body), Event: new(event), Comments: comments}
		if sub.HeadSHA != "" {
			req.CommitID = new(sub.HeadSHA)
		}
		if _, _, err := p.client.PullRequests.CreateReview(ctx, owner, name, int(ref.Number), req); err != nil {
			return forge.SubmitResult{}, fmt.Errorf("submit review: %w", err)
		}
	}
	res := forge.SubmitResult{Failed: map[string]string{}}
	for _, d := range replies {
		id, err := strconv.ParseInt(d.ThreadID, 10, 64)
		if err == nil {
			_, _, err = p.client.PullRequests.CreateCommentInReplyTo(ctx, owner, name, int(ref.Number), d.Body, id)
		}
		if err != nil {
			res.Failed[d.ID] = err.Error()
		}
	}
	return res, nil
}

func ghSide(s forge.Side) string {
	if s == forge.SideOld {
		return "LEFT"
	}
	return "RIGHT"
}

// ListComments implements forge.CommentLister: the PR's conversation
// comments, plus submitted reviews that carry a verdict or a summary.
func (p *Provider) ListComments(ctx context.Context, ref forge.ChangeRef) ([]forge.Comment, error) {
	owner, name := splitRepo(ref.Repo)
	var out []forge.Comment
	opts := &gh.IssueListCommentsOptions{ListOptions: gh.ListOptions{PerPage: 100}}
	for {
		cs, resp, err := p.client.Issues.ListComments(ctx, owner, name, int(ref.Number), opts)
		if err != nil {
			return nil, fmt.Errorf("list comments for %s: %w", ref, err)
		}
		for _, c := range cs {
			out = append(out, forge.Comment{
				ID:        strconv.FormatInt(c.GetID(), 10),
				Author:    c.GetUser().GetLogin(),
				Body:      c.GetBody(),
				CreatedAt: c.GetCreatedAt().Time,
			})
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	ropts := &gh.ListOptions{PerPage: 100}
	for {
		reviews, resp, err := p.client.PullRequests.ListReviews(ctx, owner, name, int(ref.Number), ropts)
		if err != nil {
			return nil, fmt.Errorf("list reviews for %s: %w", ref, err)
		}
		for _, r := range reviews {
			st, ok := reviewState(r.GetState())
			// A comment-only review without a summary is just its inline
			// comments, which are shown with the diff.
			if !ok || (st == forge.ReviewCommented && strings.TrimSpace(r.GetBody()) == "") {
				continue
			}
			out = append(out, forge.Comment{
				ID:        "review-" + strconv.FormatInt(r.GetID(), 10),
				Author:    r.GetUser().GetLogin(),
				Body:      r.GetBody(),
				CreatedAt: r.GetSubmittedAt().Time,
				Review:    st,
			})
		}
		if resp.NextPage == 0 {
			break
		}
		ropts.Page = resp.NextPage
	}
	forge.SortComments(out)
	return out, nil
}
