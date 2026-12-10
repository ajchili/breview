// Package gitlab implements forge.Provider for GitLab.
package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	gl "gitlab.com/gitlab-org/api/client-go"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
)

// Provider talks to one GitLab account.
type Provider struct {
	acct   config.Account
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
	return &Provider{acct: acct, client: c}, nil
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
	opts := &gl.ListMergeRequestsOptions{
		ListOptions:      gl.ListOptions{PerPage: 100, Page: 1},
		State:            gl.Ptr("opened"),
		Scope:            gl.Ptr("all"),
		ReviewerUsername: gl.Ptr(user),
	}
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
