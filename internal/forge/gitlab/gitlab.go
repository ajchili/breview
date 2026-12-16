// Package gitlab implements forge.Provider for GitLab.
package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"
	"golang.org/x/oauth2"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// Provider talks to one GitLab account.
type Provider struct {
	acct   config.Account
	token  func() (string, error) // for git over HTTPS
	client *gl.Client
}

// New creates a provider. httpClient may be nil.
func New(acct config.Account, token string, httpClient *http.Client) (*Provider, error) {
	opts := []gl.ClientOptionFunc{gl.WithBaseURL(acct.APIBaseURL())}
	if httpClient != nil {
		opts = append(opts, gl.WithHTTPClient(httpClient))
	}
	c, err := gl.NewClient(token, opts...)
	if err != nil {
		return nil, fmt.Errorf("gitlab client for %q: %w", acct.Name, err)
	}
	return &Provider{acct: acct, token: func() (string, error) { return token, nil }, client: c}, nil
}

// NewWithTokenSource creates a provider whose token can change, such as
// glab's OAuth tokens. They're sent as Bearer tokens, which GitLab also
// accepts for personal access tokens.
func NewWithTokenSource(acct config.Account, ts oauth2.TokenSource, httpClient *http.Client) (*Provider, error) {
	opts := []gl.ClientOptionFunc{gl.WithBaseURL(acct.APIBaseURL())}
	if httpClient != nil {
		opts = append(opts, gl.WithHTTPClient(httpClient))
	}
	c, err := gl.NewAuthSourceClient(gl.OAuthTokenSource{TokenSource: ts}, opts...)
	if err != nil {
		return nil, fmt.Errorf("gitlab client for %q: %w", acct.Name, err)
	}
	token := func() (string, error) {
		t, err := ts.Token()
		if err != nil {
			return "", err
		}
		return t.AccessToken, nil
	}
	return &Provider{acct: acct, token: token, client: c}, nil
}

// Account returns the account this provider serves.
func (p *Provider) Account() config.Account { return p.acct }

func (p *Provider) username(ctx context.Context) (string, error) {
	if p.acct.Username != "" {
		return p.acct.Username, nil
	}
	u, _, err := p.client.Users.CurrentUser(gl.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("look up current user: %w", err)
	}
	p.acct.Username = u.Username
	return u.Username, nil
}

// ListReviewRequested implements forge.Provider.
func (p *Provider) ListReviewRequested(ctx context.Context) ([]forge.ChangeSummary, error) {
	user, err := p.username(ctx)
	if err != nil {
		return nil, err
	}
	return p.list(ctx, &gl.ListMergeRequestsOptions{
		ListOptions:      gl.ListOptions{PerPage: 100, Page: 1},
		State:            gl.Ptr("opened"),
		Scope:            gl.Ptr("all"),
		ReviewerUsername: gl.Ptr(user),
	})
}

// ListAuthored implements forge.AuthoredLister.
func (p *Provider) ListAuthored(ctx context.Context) ([]forge.ChangeSummary, error) {
	var lists [][]forge.ChangeSummary
	for _, scope := range []string{"created_by_me", "assigned_to_me"} {
		l, err := p.list(ctx, &gl.ListMergeRequestsOptions{
			ListOptions: gl.ListOptions{PerPage: 100, Page: 1},
			State:       gl.Ptr("opened"),
			Scope:       gl.Ptr(scope),
		})
		if err != nil {
			return nil, err
		}
		lists = append(lists, l)
	}
	return forge.MergeLists(lists...), nil
}

func (p *Provider) list(ctx context.Context, opts *gl.ListMergeRequestsOptions) ([]forge.ChangeSummary, error) {
	var out []forge.ChangeSummary
	for {
		mrs, resp, err := p.client.MergeRequests.ListMergeRequests(opts, gl.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("list merge requests: %w", err)
		}
		for _, mr := range mrs {
			repo, err := projectPath(mr.WebURL)
			if err != nil {
				return nil, err
			}
			s := forge.ChangeSummary{
				Ref: forge.ChangeRef{
					Account: p.acct.Name,
					Kind:    config.GitLab,
					Host:    p.acct.Host,
					Repo:    repo,
					Number:  mr.IID,
				},
				Title: mr.Title,
				URL:   mr.WebURL,
				Draft: mr.Draft,
			}
			if mr.Author != nil {
				s.Author = mr.Author.Username
			}
			if mr.CreatedAt != nil {
				s.CreatedAt = *mr.CreatedAt
			}
			if mr.UpdatedAt != nil {
				s.UpdatedAt = *mr.UpdatedAt
			}
			out = append(out, s)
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

// projectPath extracts "group/sub/project" from an MR web URL such as
// https://gitlab.example/group/sub/project/-/merge_requests/12. GitLab may be
// served under a relative URL root, which this does not strip; the inbox only
// uses the path for display and grouping.
func projectPath(webURL string) (string, error) {
	u, err := url.Parse(webURL)
	if err != nil {
		return "", fmt.Errorf("parse merge request URL %q: %w", webURL, err)
	}
	path, _, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/-/merge_requests/")
	if !ok || path == "" {
		return "", fmt.Errorf("unexpected merge request URL %q", webURL)
	}
	return path, nil
}

// GetChange implements forge.Provider.
func (p *Provider) GetChange(ctx context.Context, ref forge.ChangeRef) (*forge.Change, error) {
	mr, _, err := p.client.MergeRequests.GetMergeRequest(ref.Repo, ref.Number, nil, gl.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("get merge request %s: %w", ref, err)
	}
	revs, _, err := p.client.MergeRequests.GetMergeRequestReviewers(ref.Repo, ref.Number, gl.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("get reviewers for %s: %w", ref, err)
	}
	approvals, _, err := p.client.MergeRequests.GetMergeRequestApprovals(ref.Repo, ref.Number, gl.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("get approvals for %s: %w", ref, err)
	}

	c := &forge.Change{
		ChangeSummary: forge.ChangeSummary{
			Ref:   ref,
			Title: mr.Title,
			URL:   mr.WebURL,
			Draft: mr.Draft,
		},
		Body:         mr.Description,
		SourceBranch: mr.SourceBranch,
		TargetBranch: mr.TargetBranch,
		HeadSHA:      mr.DiffRefs.HeadSha,
		BaseSHA:      mr.DiffRefs.BaseSha,
		StartSHA:     mr.DiffRefs.StartSha,
		Labels:       mr.Labels,
		Additions:    -1,
		Deletions:    -1,
		ChangedFiles: -1,
		Reviewers:    gitlabReviewers(mr.Reviewers, revs, approvals),
	}
	if c.HeadSHA == "" {
		c.HeadSHA = mr.SHA
	}
	p.markOutdated(ctx, ref, c.Reviewers)
	if n, err := strconv.Atoi(mr.ChangesCount); err == nil {
		c.ChangedFiles = n // "1000+" for huge MRs stays unknown
	}
	if st, ok := p.diffStats(ctx, ref); ok {
		c.Additions, c.Deletions, c.ChangedFiles = st.Additions, st.Deletions, st.FileCount
	}
	if mr.Author != nil {
		c.Author = mr.Author.Username
	}
	if mr.CreatedAt != nil {
		c.CreatedAt = *mr.CreatedAt
	}
	if mr.UpdatedAt != nil {
		c.UpdatedAt = *mr.UpdatedAt
	}
	switch mr.State {
	case "merged":
		c.State = forge.StateMerged
	case "closed", "locked":
		c.State = forge.StateClosed
	default:
		c.State = forge.StateOpen
	}
	return c, nil
}

// gitlabReviewers combines assigned reviewers, their reviewer states and the
// approval list. Approvals are authoritative for "approved"; users who
// approved without being assigned as reviewers are included too.
func gitlabReviewers(assigned []*gl.BasicUser, states []*gl.MergeRequestReviewer, approvals *gl.MergeRequestApprovals) []forge.Reviewer {
	stateOf := map[string]forge.ReviewState{}
	for _, r := range states {
		if r.User == nil {
			continue
		}
		switch r.State {
		case "requested_changes":
			stateOf[r.User.Username] = forge.ReviewChangesRequested
		case "reviewed":
			stateOf[r.User.Username] = forge.ReviewCommented
		case "approved":
			stateOf[r.User.Username] = forge.ReviewApproved
		}
	}
	if approvals != nil {
		for _, a := range approvals.ApprovedBy {
			if a != nil && a.User != nil {
				stateOf[a.User.Username] = forge.ReviewApproved
			}
		}
	}

	var out []forge.Reviewer
	seen := map[string]bool{}
	for _, u := range assigned {
		if u == nil || seen[u.Username] {
			continue
		}
		seen[u.Username] = true
		st, ok := stateOf[u.Username]
		if !ok {
			st = forge.ReviewPending
		}
		out = append(out, forge.Reviewer{Name: u.Username, State: st})
	}
	if approvals != nil {
		for _, a := range approvals.ApprovedBy {
			if a == nil || a.User == nil || seen[a.User.Username] {
				continue
			}
			seen[a.User.Username] = true
			out = append(out, forge.Reviewer{Name: a.User.Username, State: forge.ReviewApproved})
		}
	}
	return out
}

// markOutdated flags approvals and change requests made before the MR's
// latest push. GitLab doesn't record which commit a review was given on, so
// this compares the time of each reviewer's latest "approved" / "requested
// changes" system note with the newest diff version. It's best effort: on
// any error the reviewers are left as they are.
func (p *Provider) markOutdated(ctx context.Context, ref forge.ChangeRef, reviewers []forge.Reviewer) {
	decided := func(r forge.Reviewer) bool {
		return r.State == forge.ReviewApproved || r.State == forge.ReviewChangesRequested
	}
	if !slices.ContainsFunc(reviewers, decided) {
		return
	}
	versions, _, err := p.client.MergeRequests.GetMergeRequestDiffVersions(ref.Repo, ref.Number,
		&gl.GetMergeRequestDiffVersionsOptions{ListOptions: gl.ListOptions{PerPage: 100}}, gl.WithContext(ctx))
	if err != nil {
		return
	}
	var pushed time.Time
	for _, v := range versions {
		if v.CreatedAt != nil && v.CreatedAt.After(pushed) {
			pushed = *v.CreatedAt
		}
	}
	if pushed.IsZero() {
		return
	}
	notes, _, err := p.client.Notes.ListMergeRequestNotes(ref.Repo, ref.Number, &gl.ListMergeRequestNotesOptions{
		ListOptions: gl.ListOptions{PerPage: 100},
		OrderBy:     gl.Ptr("created_at"),
		Sort:        gl.Ptr("desc"),
	}, gl.WithContext(ctx))
	if err != nil {
		return
	}
	reviewedAt := map[string]time.Time{}
	for _, n := range notes {
		if !n.System || n.CreatedAt == nil || !isReviewNote(n.Body) {
			continue
		}
		if _, ok := reviewedAt[n.Author.Username]; !ok { // newest first
			reviewedAt[n.Author.Username] = *n.CreatedAt
		}
	}
	for i := range reviewers {
		r := &reviewers[i]
		at, ok := reviewedAt[r.Name]
		r.Outdated = decided(*r) && ok && pushed.After(at)
	}
}

// isReviewNote reports whether a system note records an approval or a
// change request.
func isReviewNote(body string) bool {
	return strings.HasPrefix(body, "approved this merge request") || strings.HasPrefix(body, "requested changes")
}

// GetChecks implements forge.Provider using the merge request's head
// pipeline. headSHA is unused: GitLab tracks the MR's pipeline itself.
func (p *Provider) GetChecks(ctx context.Context, ref forge.ChangeRef, _ string) ([]forge.Check, error) {
	mr, _, err := p.client.MergeRequests.GetMergeRequest(ref.Repo, ref.Number, nil, gl.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("get merge request %s: %w", ref, err)
	}
	if mr.HeadPipeline == nil {
		return nil, nil
	}
	opts := &gl.ListJobsOptions{ListOptions: gl.ListOptions{PerPage: 100, Page: 1}}
	var out []forge.Check
	for {
		jobs, resp, err := p.client.Jobs.ListPipelineJobs(ref.Repo, mr.HeadPipeline.ID, opts, gl.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("list pipeline jobs: %w", err)
		}
		for _, j := range jobs {
			out = append(out, forge.Check{
				Name:        j.Name,
				Status:      jobStatus(j.Status),
				Description: j.Stage,
				URL:         j.WebURL,
				Optional:    j.AllowFailure,
			})
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return out, nil
}

func jobStatus(s string) forge.CheckStatus {
	switch s {
	case "running":
		return forge.CheckRunning
	case "success":
		return forge.CheckSuccess
	case "failed":
		return forge.CheckFailure
	case "canceled", "canceling":
		return forge.CheckCancelled
	case "skipped":
		return forge.CheckSkipped
	case "manual":
		return forge.CheckNeutral
	}
	return forge.CheckPending // created, pending, preparing, scheduled, waiting_*
}

// GetDiff implements forge.Provider using the paginated MR diffs endpoint.
// Files GitLab marks too_large or collapsed come back Unavailable.
func (p *Provider) GetDiff(ctx context.Context, ref forge.ChangeRef) ([]diff.File, error) {
	opts := &gl.ListMergeRequestDiffsOptions{ListOptions: gl.ListOptions{PerPage: 100, Page: 1}}
	var out []diff.File
	for {
		files, resp, err := p.client.MergeRequests.ListMergeRequestDiffs(ref.Repo, ref.Number, opts, gl.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("list diffs for %s: %w", ref, err)
		}
		for _, f := range files {
			df := diff.File{OldPath: f.OldPath, NewPath: f.NewPath, Status: diff.Modified}
			switch {
			case f.NewFile:
				df.Status = diff.Added
			case f.DeletedFile:
				df.Status = diff.Deleted
			case f.RenamedFile:
				df.Status = diff.Renamed
			}
			switch {
			case f.TooLarge || (f.Collapsed && f.Diff == ""):
				df.Unavailable = true
			case strings.HasPrefix(f.Diff, "Binary files"):
				df.Binary = true
			default:
				if df.Hunks, err = diff.ParseHunks(f.Diff); err != nil {
					return nil, fmt.Errorf("%s: %w", df.Path(), err)
				}
				df.CountLines()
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

// ListThreads implements forge.Provider using MR discussions that are
// attached to diff lines.
func (p *Provider) ListThreads(ctx context.Context, ref forge.ChangeRef) ([]forge.Thread, error) {
	opts := &gl.ListMergeRequestDiscussionsOptions{ListOptions: gl.ListOptions{PerPage: 100, Page: 1}}
	var out []forge.Thread
	for {
		ds, resp, err := p.client.Discussions.ListMergeRequestDiscussions(ref.Repo, ref.Number, opts, gl.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("list discussions for %s: %w", ref, err)
		}
		for _, d := range ds {
			if t, ok := gitlabThread(d); ok {
				out = append(out, t)
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	forge.SortThreads(out)
	return out, nil
}

func gitlabThread(d *gl.Discussion) (forge.Thread, bool) {
	if d == nil || len(d.Notes) == 0 || d.Notes[0].Position == nil || d.Notes[0].System {
		return forge.Thread{}, false
	}
	first := d.Notes[0]
	pos := first.Position
	t := forge.Thread{ID: d.ID, Path: pos.NewPath, Side: forge.SideNew, Line: int(pos.NewLine), Resolved: first.Resolved}
	if pos.NewLine == 0 {
		t.Path, t.Side, t.Line = pos.OldPath, forge.SideOld, int(pos.OldLine)
	}
	for _, n := range d.Notes {
		if n.System {
			continue
		}
		c := forge.Comment{ID: strconv.FormatInt(n.ID, 10), Author: n.Author.Username, Body: n.Body}
		if n.CreatedAt != nil {
			c.CreatedAt = *n.CreatedAt
		}
		t.Comments = append(t.Comments, c)
	}
	return t, len(t.Comments) > 0
}

// CloneSource implements forge.Cloner. refs/merge-requests/N/head lives in
// the target project, so forks need no extra remote.
func (p *Provider) CloneSource(ctx context.Context, ref forge.ChangeRef) (forge.CloneSource, error) {
	mr, _, err := p.client.MergeRequests.GetMergeRequest(ref.Repo, ref.Number, nil, gl.WithContext(ctx))
	if err != nil {
		return forge.CloneSource{}, fmt.Errorf("get merge request %s: %w", ref, err)
	}
	proj, _, err := p.client.Projects.GetProject(ref.Repo, nil, gl.WithContext(ctx))
	if err != nil {
		return forge.CloneSource{}, fmt.Errorf("get project %s: %w", ref.Repo, err)
	}
	token, err := p.token()
	if err != nil {
		return forge.CloneSource{}, err
	}
	return forge.CloneSource{
		URL:      proj.HTTPURLToRepo,
		HeadRef:  fmt.Sprintf("refs/merge-requests/%d/head", ref.Number),
		BaseRef:  "refs/heads/" + mr.TargetBranch,
		HeadSHA:  mr.SHA,
		Username: "oauth2",
		Token:    token,
	}, nil
}

// SubmitReview implements forge.ReviewSubmitter with GitLab's draft
// notes: every draft (and the summary) becomes a draft note, then one
// bulk publish posts them with the reviewer state; approval is a separate
// call. If creating a draft note fails, the ones already created are
// deleted so nothing half-finished is left on the server.
//
// bulk_publish publishes all of the user's draft notes on the MR,
// including any started in the web UI.
func (p *Provider) SubmitReview(ctx context.Context, ref forge.ChangeRef, sub forge.ReviewSubmission) (forge.SubmitResult, error) {
	var created []int64
	cleanup := func() {
		for _, id := range created {
			_, _ = p.client.DraftNotes.DeleteDraftNote(ref.Repo, ref.Number, id, gl.WithContext(ctx))
		}
	}
	create := func(opt *gl.CreateDraftNoteOptions) error {
		n, _, err := p.client.DraftNotes.CreateDraftNote(ref.Repo, ref.Number, opt, gl.WithContext(ctx))
		if err == nil {
			created = append(created, n.ID)
		}
		return err
	}
	for _, d := range sub.Drafts {
		opt := &gl.CreateDraftNoteOptions{Note: gl.Ptr(d.Body)}
		switch {
		case d.Kind == forge.DraftReply:
			opt.InReplyToDiscussionID = gl.Ptr(d.ThreadID)
		case d.Position != nil:
			pos := d.Position
			oldPath := pos.OldPath
			if oldPath == "" {
				oldPath = pos.Path
			}
			po := &gl.PositionOptions{
				PositionType: gl.Ptr("text"),
				BaseSHA:      gl.Ptr(sub.BaseSHA), StartSHA: gl.Ptr(sub.StartSHA), HeadSHA: gl.Ptr(sub.HeadSHA),
				NewPath: gl.Ptr(pos.Path), OldPath: gl.Ptr(oldPath),
			}
			if pos.Side == forge.SideOld {
				po.OldLine = gl.Ptr(int64(pos.Line))
			} else {
				po.NewLine = gl.Ptr(int64(pos.Line))
				if pos.OldLine > 0 {
					po.OldLine = gl.Ptr(int64(pos.OldLine))
				}
			}
			opt.Note = gl.Ptr(pos.RangeNote(gitlabSuggestions(d.Body, pos)))
			opt.Position = po
		}
		if err := create(opt); err != nil {
			cleanup()
			return forge.SubmitResult{}, fmt.Errorf("draft comment: %w", err)
		}
	}
	if strings.TrimSpace(sub.Body) != "" {
		if err := create(&gl.CreateDraftNoteOptions{Note: gl.Ptr(sub.Body)}); err != nil {
			cleanup()
			return forge.SubmitResult{}, fmt.Errorf("review summary: %w", err)
		}
	}

	in := map[string]string{}
	switch sub.Verdict {
	case forge.VerdictRequestChanges:
		in["reviewer_state"] = "requested_changes"
	case forge.VerdictComment:
		in["reviewer_state"] = "reviewed"
	case forge.VerdictApprove:
	default:
		cleanup()
		return forge.SubmitResult{}, fmt.Errorf("unknown verdict %q", sub.Verdict)
	}
	if len(created) > 0 || len(in) > 0 {
		path := fmt.Sprintf("projects/%s/merge_requests/%d/draft_notes/bulk_publish", gl.PathEscape(ref.Repo), ref.Number)
		req, err := p.client.NewRequest(http.MethodPost, path, in, []gl.RequestOptionFunc{gl.WithContext(ctx)})
		if err == nil {
			_, err = p.client.Do(req, nil)
		}
		if err != nil {
			cleanup()
			return forge.SubmitResult{}, fmt.Errorf("publish review: %w", err)
		}
	}
	res := forge.SubmitResult{Failed: map[string]string{}}
	if sub.Verdict == forge.VerdictApprove {
		opt := &gl.ApproveMergeRequestOptions{}
		if sub.HeadSHA != "" {
			opt.SHA = gl.Ptr(sub.HeadSHA)
		}
		if _, _, err := p.client.MergeRequestApprovals.ApproveMergeRequest(ref.Repo, ref.Number, opt, gl.WithContext(ctx)); err != nil {
			res.VerdictError = "approve: " + err.Error()
		}
	}
	return res, nil
}

// gitlabSuggestions rewrites suggestion fences for a range: GitLab anchors
// the comment on the last line and needs `suggestion:-N+0` to cover the
// N lines above it (GitHub and Gitea infer the range).
func gitlabSuggestions(body string, pos *forge.Position) string {
	if !pos.IsRange() || pos.StartSide != forge.SideNew || pos.Side != forge.SideNew {
		return body
	}
	return strings.ReplaceAll(body, "```suggestion\n", fmt.Sprintf("```suggestion:-%d+0\n", pos.Line-pos.StartLine))
}

// SetResolved implements forge.ThreadResolver.
func (p *Provider) SetResolved(ctx context.Context, ref forge.ChangeRef, t forge.Thread, resolved bool) error {
	opt := &gl.ResolveMergeRequestDiscussionOptions{Resolved: gl.Ptr(resolved)}
	if _, _, err := p.client.Discussions.ResolveMergeRequestDiscussion(ref.Repo, ref.Number, t.ID, opt, gl.WithContext(ctx)); err != nil {
		return fmt.Errorf("resolve discussion: %w", err)
	}
	return nil
}

// ListComments implements forge.CommentLister: the MR's notes that aren't
// on a diff line (those are threads), plus approvals and change requests,
// which GitLab records as system notes.
func (p *Provider) ListComments(ctx context.Context, ref forge.ChangeRef) ([]forge.Comment, error) {
	opts := &gl.ListMergeRequestNotesOptions{
		ListOptions: gl.ListOptions{PerPage: 100, Page: 1},
		OrderBy:     gl.Ptr("created_at"),
		Sort:        gl.Ptr("asc"),
	}
	var out []forge.Comment
	for {
		notes, resp, err := p.client.Notes.ListMergeRequestNotes(ref.Repo, ref.Number, opts, gl.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("list comments for %s: %w", ref, err)
		}
		for _, n := range notes {
			c := forge.Comment{ID: strconv.FormatInt(n.ID, 10), Author: n.Author.Username, Body: n.Body}
			if n.CreatedAt != nil {
				c.CreatedAt = *n.CreatedAt
			}
			switch {
			case n.System && strings.HasPrefix(n.Body, "approved this merge request"):
				c.Review, c.Body = forge.ReviewApproved, ""
			case n.System && strings.HasPrefix(n.Body, "requested changes"):
				c.Review, c.Body = forge.ReviewChangesRequested, ""
			case n.System, n.Position != nil, n.Type == "DiffNote":
				continue // events, and comments on diff lines
			}
			out = append(out, c)
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	forge.SortComments(out)
	return out, nil
}

const diffStatsQuery = `query($path: ID!, $iid: String!) {
  project(fullPath: $path) {
    mergeRequest(iid: $iid) {
      diffStatsSummary { additions deletions fileCount }
    }
  }
}`

type diffStatsSummary struct {
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
	FileCount int `json:"fileCount"`
}

// diffStats asks GraphQL for the MR's line counts, which the REST API
// doesn't report. ok is false if they can't be had (old GitLab, a token
// without API scope…): the counts then stay unknown, as before.
func (p *Provider) diffStats(ctx context.Context, ref forge.ChangeRef) (diffStatsSummary, bool) {
	var resp struct {
		Data struct {
			Project *struct {
				MergeRequest *struct {
					DiffStatsSummary *diffStatsSummary `json:"diffStatsSummary"`
				} `json:"mergeRequest"`
			} `json:"project"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	q := gl.GraphQLQuery{Query: diffStatsQuery, Variables: map[string]any{
		"path": ref.Repo,
		"iid":  strconv.FormatInt(ref.Number, 10),
	}}
	if _, err := p.client.GraphQL.Do(q, &resp, gl.WithContext(ctx)); err != nil || len(resp.Errors) > 0 {
		return diffStatsSummary{}, false
	}
	pr := resp.Data.Project
	if pr == nil || pr.MergeRequest == nil || pr.MergeRequest.DiffStatsSummary == nil {
		return diffStatsSummary{}, false
	}
	return *pr.MergeRequest.DiffStatsSummary, true
}
