// Package gitea implements forge.Provider for Gitea.
//
// The inbox query uses Gitea's REST API directly because the Go SDK
// (code.gitea.io/sdk/gitea v0.25) does not expose the review_requested
// filter on /repos/issues/search.
package gitea

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// Provider talks to one Gitea account.
type Provider struct {
	acct   config.Account
	token  string
	client *http.Client
}

// New creates a provider. httpClient may be nil.
func New(acct config.Account, token string, httpClient *http.Client) *Provider {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Provider{acct: acct, token: token, client: httpClient}
}

// Account returns the account this provider serves.
func (p *Provider) Account() config.Account { return p.acct }

// pageSize matches Gitea's default MAX_RESPONSE_ITEMS.
const pageSize = 50

type issue struct {
	Number    int64     `json:"number"`
	Title     string    `json:"title"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	User      struct {
		Login string `json:"login"`
	} `json:"user"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest *struct {
		Draft bool `json:"draft"`
	} `json:"pull_request"`
}

// ListReviewRequested implements forge.Provider.
func (p *Provider) ListReviewRequested(ctx context.Context) ([]forge.ChangeSummary, error) {
	out, err := p.search(ctx, "review_requested")
	if err != nil {
		return nil, fmt.Errorf("search review requests: %w", err)
	}
	return out, nil
}

// ListAuthored implements forge.AuthoredLister.
func (p *Provider) ListAuthored(ctx context.Context) ([]forge.ChangeSummary, error) {
	created, err := p.search(ctx, "created")
	if err != nil {
		return nil, fmt.Errorf("search your pull requests: %w", err)
	}
	assigned, err := p.search(ctx, "assigned")
	if err != nil {
		return nil, fmt.Errorf("search pull requests assigned to you: %w", err)
	}
	return forge.MergeLists(created, assigned), nil
}

// search lists open pull requests matching one of the issue search's
// "involving me" filters (review_requested, created, …).
func (p *Provider) search(ctx context.Context, filter string) ([]forge.ChangeSummary, error) {
	var out []forge.ChangeSummary
	for page := 1; ; page++ {
		q := url.Values{
			"type":  {"pulls"},
			"state": {"open"},
			filter:  {"true"},
			"limit": {strconv.Itoa(pageSize)},
			"page":  {strconv.Itoa(page)},
		}
		var issues []issue
		if err := p.get(ctx, "/repos/issues/search?"+q.Encode(), &issues); err != nil {
			return nil, err
		}
		for _, is := range issues {
			out = append(out, forge.ChangeSummary{
				Ref: forge.ChangeRef{
					Account: p.acct.Name,
					Kind:    config.Gitea,
					Host:    p.acct.Host,
					Repo:    is.Repository.FullName,
					Number:  is.Number,
				},
				Title:     is.Title,
				Author:    is.User.Login,
				URL:       is.HTMLURL,
				Draft:     is.PullRequest != nil && is.PullRequest.Draft,
				CreatedAt: is.CreatedAt,
				UpdatedAt: is.UpdatedAt,
			})
		}
		if len(issues) < pageSize || len(out) >= forge.MaxInboxItems {
			break
		}
	}
	if len(out) > forge.MaxInboxItems {
		out = out[:forge.MaxInboxItems]
	}
	return out, nil
}

func (p *Provider) get(ctx context.Context, path string, v any) error {
	body, err := p.getRaw(ctx, path, "application/json", 32<<20)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// errTooLarge means a response exceeded the size limit.
var errTooLarge = errors.New("response too large")

func (p *Provider) getRaw(ctx context.Context, path, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.acct.APIBaseURL()+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "token "+p.token)
	req.Header.Set("Accept", accept)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GET %s: HTTP %d: %s", req.URL.Path, resp.StatusCode, body)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errTooLarge
	}
	return body, nil
}

func repoPath(ref forge.ChangeRef) string {
	owner, name, _ := strings.Cut(ref.Repo, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

type pull struct {
	issue
	Body      string `json:"body"`
	State     string `json:"state"`
	Merged    bool   `json:"merged"`
	Draft     bool   `json:"draft"`
	Head      branch `json:"head"`
	Base      branch `json:"base"`
	MergeBase string `json:"merge_base"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	RequestedReviewers []struct {
		Login string `json:"login"`
	} `json:"requested_reviewers"`
	RequestedTeams []struct {
		Name string `json:"name"`
	} `json:"requested_reviewers_teams"`
	Additions    *int `json:"additions"`
	Deletions    *int `json:"deletions"`
	ChangedFiles *int `json:"changed_files"`
}

type branch struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		CloneURL string `json:"clone_url"`
	} `json:"repo"`
}

type review struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	State       string    `json:"state"`
	CommitID    string    `json:"commit_id"`
	Dismissed   bool      `json:"dismissed"`
	SubmittedAt time.Time `json:"submitted_at"`
}

func intOr(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

// GetChange implements forge.Provider.
func (p *Provider) GetChange(ctx context.Context, ref forge.ChangeRef) (*forge.Change, error) {
	base := fmt.Sprintf("%s/pulls/%d", repoPath(ref), ref.Number)
	var pr pull
	if err := p.get(ctx, base, &pr); err != nil {
		return nil, fmt.Errorf("get pull request %s: %w", ref, err)
	}

	var events []forge.ReviewEvent
	for page := 1; ; page++ {
		var reviews []review
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := p.get(ctx, base+"/reviews?"+q.Encode(), &reviews); err != nil {
			return nil, fmt.Errorf("list reviews for %s: %w", ref, err)
		}
		for _, r := range reviews {
			st, ok := reviewState(r.State, r.Dismissed)
			if ok {
				events = append(events, forge.ReviewEvent{User: r.User.Login, State: st, At: r.SubmittedAt, Commit: r.CommitID})
			}
		}
		if len(reviews) < pageSize {
			break
		}
	}

	var users, teams []string
	for _, u := range pr.RequestedReviewers {
		users = append(users, u.Login)
	}
	for _, t := range pr.RequestedTeams {
		teams = append(teams, t.Name)
	}

	c := &forge.Change{
		ChangeSummary: forge.ChangeSummary{
			Ref:       ref,
			Title:     pr.Title,
			Author:    pr.User.Login,
			URL:       pr.HTMLURL,
			Draft:     pr.Draft,
			CreatedAt: pr.CreatedAt,
			UpdatedAt: pr.UpdatedAt,
		},
		Body:         pr.Body,
		State:        forge.StateOpen,
		SourceBranch: pr.Head.Ref,
		TargetBranch: pr.Base.Ref,
		HeadSHA:      pr.Head.SHA,
		BaseSHA:      pr.MergeBase,
		Additions:    intOr(pr.Additions, -1),
		Deletions:    intOr(pr.Deletions, -1),
		ChangedFiles: intOr(pr.ChangedFiles, -1),
		Reviewers:    forge.MergeReviewers(users, teams, events),
	}
	if c.BaseSHA == "" {
		c.BaseSHA = pr.Base.SHA
	}
	forge.MarkOutdated(c.Reviewers, c.HeadSHA)
	switch {
	case pr.Merged:
		c.State = forge.StateMerged
	case pr.State == "closed":
		c.State = forge.StateClosed
	}
	for _, l := range pr.Labels {
		c.Labels = append(c.Labels, l.Name)
	}
	return c, nil
}

func reviewState(s string, dismissed bool) (forge.ReviewState, bool) {
	if dismissed {
		return forge.ReviewDismissed, true
	}
	switch s {
	case "APPROVED":
		return forge.ReviewApproved, true
	case "REQUEST_CHANGES":
		return forge.ReviewChangesRequested, true
	case "COMMENT":
		return forge.ReviewCommented, true
	}
	// PENDING is an unsubmitted draft; REQUEST_REVIEW is a review request,
	// already covered by requested_reviewers.
	return "", false
}

// GetChecks implements forge.Provider using the combined commit status,
// which includes Gitea Actions results.
func (p *Provider) GetChecks(ctx context.Context, ref forge.ChangeRef, headSHA string) ([]forge.Check, error) {
	var combined struct {
		Statuses []struct {
			Context     string `json:"context"`
			Status      string `json:"status"`
			TargetURL   string `json:"target_url"`
			Description string `json:"description"`
		} `json:"statuses"`
	}
	path := fmt.Sprintf("%s/commits/%s/status", repoPath(ref), url.PathEscape(headSHA))
	if err := p.get(ctx, path, &combined); err != nil {
		return nil, fmt.Errorf("get commit status: %w", err)
	}
	out := make([]forge.Check, 0, len(combined.Statuses))
	for _, s := range combined.Statuses {
		out = append(out, forge.Check{
			Name:        s.Context,
			Status:      commitStatus(s.Status),
			Description: s.Description,
			URL:         s.TargetURL,
		})
	}
	return out, nil
}

func commitStatus(s string) forge.CheckStatus {
	switch s {
	case "success":
		return forge.CheckSuccess
	case "failure", "error":
		return forge.CheckFailure
	case "warning":
		return forge.CheckNeutral
	}
	return forge.CheckPending
}

// maxDiffBytes caps the raw diff download; bigger PRs need the local-clone
// path (planned) instead.
const maxDiffBytes = 64 << 20

// GetDiff implements forge.Provider using the raw .diff endpoint.
func (p *Provider) GetDiff(ctx context.Context, ref forge.ChangeRef) ([]diff.File, error) {
	path := fmt.Sprintf("%s/pulls/%d.diff", repoPath(ref), ref.Number)
	body, err := p.getRaw(ctx, path, "text/plain", maxDiffBytes)
	if errors.Is(err, errTooLarge) {
		return nil, fmt.Errorf("diff for %s is larger than %d MB", ref, maxDiffBytes>>20)
	}
	if err != nil {
		return nil, fmt.Errorf("get diff for %s: %w", ref, err)
	}
	files, err := diff.ParseGitDiff(string(body))
	if err != nil {
		return nil, fmt.Errorf("parse diff for %s: %w", ref, err)
	}
	return files, nil
}

type reviewComment struct {
	ID               int64     `json:"id"`
	Body             string    `json:"body"`
	Path             string    `json:"path"`
	Position         int       `json:"position"`
	OriginalPosition int       `json:"original_position"`
	CreatedAt        time.Time `json:"created_at"`
	User             struct {
		Login string `json:"login"`
	} `json:"user"`
	Resolver *struct {
		Login string `json:"login"`
	} `json:"resolver"`
}

// ListThreads implements forge.Provider. Gitea exposes inline comments per
// review; comments on the same path, side and line form one thread. A
// positive position is a line in the new file; otherwise original_position
// is a line in the old file.
func (p *Provider) ListThreads(ctx context.Context, ref forge.ChangeRef) ([]forge.Thread, error) {
	base := fmt.Sprintf("%s/pulls/%d/reviews", repoPath(ref), ref.Number)
	var reviews []struct {
		ID            int64 `json:"id"`
		CommentsCount int   `json:"comments_count"`
	}
	for page := 1; ; page++ {
		var batch []struct {
			ID            int64 `json:"id"`
			CommentsCount int   `json:"comments_count"`
		}
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := p.get(ctx, base+"?"+q.Encode(), &batch); err != nil {
			return nil, fmt.Errorf("list reviews for %s: %w", ref, err)
		}
		reviews = append(reviews, batch...)
		if len(batch) < pageSize {
			break
		}
	}

	type key struct {
		path string
		side forge.Side
		line int
	}
	threads := map[key]*forge.Thread{}
	var order []key
	for _, r := range reviews {
		if r.CommentsCount == 0 {
			continue
		}
		var comments []reviewComment
		if err := p.get(ctx, fmt.Sprintf("%s/%d/comments", base, r.ID), &comments); err != nil {
			return nil, fmt.Errorf("list review comments for %s: %w", ref, err)
		}
		for _, c := range comments {
			k := key{c.Path, forge.SideNew, c.Position}
			if c.Position <= 0 {
				k = key{c.Path, forge.SideOld, c.OriginalPosition}
			}
			t, ok := threads[k]
			if !ok {
				t = &forge.Thread{ID: strconv.FormatInt(c.ID, 10), Path: k.path, Side: k.side, Line: k.line}
				threads[k] = t
				order = append(order, k)
			}
			if c.Resolver != nil {
				t.Resolved = true
			}
			t.Comments = append(t.Comments, forge.Comment{ID: strconv.FormatInt(c.ID, 10), Author: c.User.Login, Body: c.Body, CreatedAt: c.CreatedAt})
		}
	}
	out := make([]forge.Thread, 0, len(order))
	for _, k := range order {
		t := threads[k]
		slices.SortStableFunc(t.Comments, func(a, b forge.Comment) int { return a.CreatedAt.Compare(b.CreatedAt) })
		out = append(out, *t)
	}
	forge.SortThreads(out)
	return out, nil
}

// CloneSource implements forge.Cloner. refs/pull/N/head lives in the base
// repository, so forks need no extra remote.
func (p *Provider) CloneSource(ctx context.Context, ref forge.ChangeRef) (forge.CloneSource, error) {
	var pr pull
	if err := p.get(ctx, fmt.Sprintf("%s/pulls/%d", repoPath(ref), ref.Number), &pr); err != nil {
		return forge.CloneSource{}, fmt.Errorf("get pull request %s: %w", ref, err)
	}
	user := p.acct.Username
	if user == "" {
		user = "oauth2" // placeholder; Gitea accepts a token as the basic-auth password
	}
	return forge.CloneSource{
		URL:      pr.Base.Repo.CloneURL,
		HeadRef:  fmt.Sprintf("refs/pull/%d/head", ref.Number),
		BaseRef:  "refs/heads/" + pr.Base.Ref,
		HeadSHA:  pr.Head.SHA,
		Username: user,
		Token:    p.token,
	}, nil
}

// send makes a JSON request; out may be nil.
func (p *Provider) send(ctx context.Context, method, path string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, p.acct.APIBaseURL()+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+p.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: HTTP %d: %s", method, req.URL.Path, resp.StatusCode, bytes.TrimSpace(body))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type newReviewComment struct {
	Path        string `json:"path"`
	Body        string `json:"body"`
	NewPosition int    `json:"new_position,omitempty"`
	OldPosition int    `json:"old_position,omitempty"`
}

// SubmitReview implements forge.ReviewSubmitter: one review with the
// inline comments and verdict, then replies one by one. Gitea anchors a
// comment to a single line, so a range goes on its last line with a
// "Lines X–Y" note.
func (p *Provider) SubmitReview(ctx context.Context, ref forge.ChangeRef, sub forge.ReviewSubmission) (forge.SubmitResult, error) {
	var comments []newReviewComment
	var replies []forge.Draft
	for _, d := range sub.Drafts {
		switch {
		case d.Kind == forge.DraftReply:
			replies = append(replies, d)
		case d.Position != nil:
			pos := d.Position
			c := newReviewComment{Path: pos.Path, Body: pos.RangeNote(d.Body)}
			if pos.Side == forge.SideOld {
				c.OldPosition = pos.Line
			} else {
				c.NewPosition = pos.Line
			}
			comments = append(comments, c)
		}
	}
	event := map[forge.Verdict]string{
		forge.VerdictComment:        "COMMENT",
		forge.VerdictApprove:        "APPROVED",
		forge.VerdictRequestChanges: "REQUEST_CHANGES",
	}[sub.Verdict]
	if event == "" {
		return forge.SubmitResult{}, fmt.Errorf("unknown verdict %q", sub.Verdict)
	}
	base := fmt.Sprintf("%s/pulls/%d", repoPath(ref), ref.Number)
	if len(comments) > 0 || strings.TrimSpace(sub.Body) != "" || sub.Verdict != forge.VerdictComment {
		in := map[string]any{"body": sub.Body, "event": event, "comments": comments}
		if sub.HeadSHA != "" {
			in["commit_id"] = sub.HeadSHA
		}
		if err := p.send(ctx, http.MethodPost, base+"/reviews", in, nil); err != nil {
			return forge.SubmitResult{}, fmt.Errorf("submit review: %w", err)
		}
	}
	res := forge.SubmitResult{Failed: map[string]string{}}
	for _, d := range replies {
		path := fmt.Sprintf("%s/comments/%s/replies", base, url.PathEscape(d.ThreadID))
		if err := p.send(ctx, http.MethodPost, path, map[string]string{"body": d.Body}, nil); err != nil {
			res.Failed[d.ID] = err.Error()
		}
	}
	return res, nil
}

// SetResolved implements forge.ThreadResolver. The endpoints were added
// in Gitea 1.26; a thread is identified by its first comment.
func (p *Provider) SetResolved(ctx context.Context, ref forge.ChangeRef, t forge.Thread, resolved bool) error {
	action := "unresolve"
	if resolved {
		action = "resolve"
	}
	path := fmt.Sprintf("%s/pulls/comments/%s/%s", repoPath(ref), url.PathEscape(t.ID), action)
	return p.send(ctx, http.MethodPost, path, map[string]any{}, nil)
}

// ListComments implements forge.CommentLister: the PR's conversation
// comments, plus submitted reviews that carry a verdict or a summary.
func (p *Provider) ListComments(ctx context.Context, ref forge.ChangeRef) ([]forge.Comment, error) {
	base := repoPath(ref)
	var out []forge.Comment
	// This endpoint isn't paginated: it returns every comment.
	var cs []struct {
		ID   int64 `json:"id"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Body      string    `json:"body"`
		CreatedAt time.Time `json:"created_at"`
	}
	if err := p.get(ctx, fmt.Sprintf("%s/issues/%d/comments", base, ref.Number), &cs); err != nil {
		return nil, fmt.Errorf("list comments for %s: %w", ref, err)
	}
	for _, c := range cs {
		out = append(out, forge.Comment{ID: strconv.FormatInt(c.ID, 10), Author: c.User.Login, Body: c.Body, CreatedAt: c.CreatedAt})
	}
	for page := 1; ; page++ {
		var reviews []review
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := p.get(ctx, fmt.Sprintf("%s/pulls/%d/reviews?%s", base, ref.Number, q.Encode()), &reviews); err != nil {
			return nil, fmt.Errorf("list reviews for %s: %w", ref, err)
		}
		for _, r := range reviews {
			st, ok := reviewState(r.State, r.Dismissed)
			if !ok || (st == forge.ReviewCommented && strings.TrimSpace(r.Body) == "") {
				continue
			}
			out = append(out, forge.Comment{
				ID: "review-" + strconv.FormatInt(r.ID, 10), Author: r.User.Login, Body: r.Body, CreatedAt: r.SubmittedAt, Review: st,
			})
		}
		if len(reviews) < pageSize {
			break
		}
	}
	forge.SortComments(out)
	return out, nil
}
