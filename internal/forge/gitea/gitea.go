// Package gitea implements forge.Provider for Gitea.
//
// The inbox query uses Gitea's REST API directly because the Go SDK
// (code.gitea.io/sdk/gitea v0.25) does not expose the review_requested
// filter on /repos/issues/search.
package gitea

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ajchili/breview/internal/config"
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
	var out []forge.ChangeSummary
	for page := 1; ; page++ {
		q := url.Values{
			"type":             {"pulls"},
			"state":            {"open"},
			"review_requested": {"true"},
			"limit":            {strconv.Itoa(pageSize)},
			"page":             {strconv.Itoa(page)},
		}
		var issues []issue
		if err := p.get(ctx, "/repos/issues/search?"+q.Encode(), &issues); err != nil {
			return nil, fmt.Errorf("search review requests: %w", err)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.acct.APIBaseURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "token "+p.token)
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s: HTTP %d: %s", req.URL.Path, resp.StatusCode, body)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decode %s: %w", req.URL.Path, err)
	}
	return nil
}
