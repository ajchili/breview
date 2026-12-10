// Package github implements forge.Provider for GitHub and GitHub Enterprise.
package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	gh "github.com/google/go-github/v93/github"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

// Provider talks to one GitHub account.
type Provider struct {
	acct   config.Account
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
	return &Provider{acct: acct, client: c}, nil
}

// Account returns the account this provider serves.
func (p *Provider) Account() config.Account { return p.acct }

// reviewRequestedQuery matches GitHub's own "Review requests" view, which
// includes requests made to teams the user belongs to.
const reviewRequestedQuery = "is:pr is:open archived:false review-requested:@me"

// ListReviewRequested implements forge.Provider.
func (p *Provider) ListReviewRequested(ctx context.Context) ([]forge.ChangeSummary, error) {
	opts := &gh.SearchOptions{Sort: "updated", Order: "desc", ListOptions: gh.ListOptions{PerPage: 100}}
	var out []forge.ChangeSummary
	for {
		res, resp, err := p.client.Search.Issues(ctx, reviewRequestedQuery, opts)
		if err != nil {
			return nil, fmt.Errorf("search review requests: %w", err)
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
