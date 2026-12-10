package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ajchili/breview/internal/forge"
)

// graphqlURL derives the GraphQL endpoint from the REST base:
// https://api.github.com → https://api.github.com/graphql and
// https://ghe/api/v3 → https://ghe/api/graphql.
func (p *Provider) graphqlURL() string {
	base := p.acct.APIBaseURL()
	if strings.HasSuffix(base, "/api/v3") {
		return strings.TrimSuffix(base, "/v3") + "/graphql"
	}
	return base + "/graphql"
}

type gqlError struct {
	Message string `json:"message"`
}

// graphql runs a query; out receives the "data" object.
func (p *Provider) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	req, err := p.client.NewRequest(ctx, http.MethodPost, p.graphqlURL(), map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	var resp struct {
		Data   any        `json:"data"`
		Errors []gqlError `json:"errors"`
	}
	resp.Data = out
	if _, err := p.client.Do(req, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, e := range resp.Errors {
			msgs[i] = e.Message
		}
		return errors.New("graphql: " + strings.Join(msgs, "; "))
	}
	return nil
}

const viewedQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      id
      files(first: 100, after: $after) {
        nodes { path viewerViewedState }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

type viewedPage struct {
	Repository struct {
		PullRequest struct {
			ID    string `json:"id"`
			Files struct {
				Nodes []struct {
					Path  string `json:"path"`
					State string `json:"viewerViewedState"`
				} `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"files"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

// prState fetches the PR node ID and each file's viewed state. GitHub's
// DISMISSED state (viewed, then changed by a new push) counts as not viewed.
func (p *Provider) prState(ctx context.Context, ref forge.ChangeRef) (string, map[string]bool, error) {
	owner, name := splitRepo(ref.Repo)
	viewed := map[string]bool{}
	var id string
	var after any
	for {
		var page viewedPage
		vars := map[string]any{"owner": owner, "name": name, "number": ref.Number, "after": after}
		if err := p.graphql(ctx, viewedQuery, vars, &page); err != nil {
			return "", nil, err
		}
		pr := page.Repository.PullRequest
		id = pr.ID
		for _, f := range pr.Files.Nodes {
			viewed[f.Path] = f.State == "VIEWED"
		}
		if !pr.Files.PageInfo.HasNextPage {
			break
		}
		after = pr.Files.PageInfo.EndCursor
	}
	if id == "" {
		return "", nil, fmt.Errorf("pull request %s not found", ref)
	}
	return id, viewed, nil
}

// ViewedFiles implements forge.ViewedSyncer.
func (p *Provider) ViewedFiles(ctx context.Context, ref forge.ChangeRef) (map[string]bool, error) {
	_, viewed, err := p.prState(ctx, ref)
	return viewed, err
}

// SetViewed implements forge.ViewedSyncer.
func (p *Provider) SetViewed(ctx context.Context, ref forge.ChangeRef, path string, viewed bool) error {
	id, _, err := p.prState(ctx, ref)
	if err != nil {
		return err
	}
	mutation := "unmarkFileAsViewed"
	if viewed {
		mutation = "markFileAsViewed"
	}
	q := fmt.Sprintf(`mutation($id: ID!, $path: String!) { %s(input: {pullRequestId: $id, path: $path}) { clientMutationId } }`, mutation)
	var out map[string]any
	return p.graphql(ctx, q, map[string]any{"id": id, "path": path}, &out)
}

const threadsQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $after) {
        nodes { id isResolved comments(first: 1) { nodes { databaseId } } }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

// reviewThread links a GraphQL review thread to its REST root comment.
type reviewThread struct {
	nodeID   string
	rootID   int64
	resolved bool
}

// reviewThreads lists the PR's review threads.
func (p *Provider) reviewThreads(ctx context.Context, ref forge.ChangeRef) ([]reviewThread, error) {
	owner, name := splitRepo(ref.Repo)
	var out []reviewThread
	var after any
	for {
		var page struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						Nodes []struct {
							ID         string `json:"id"`
							IsResolved bool   `json:"isResolved"`
							Comments   struct {
								Nodes []struct {
									DatabaseID int64 `json:"databaseId"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": name, "number": ref.Number, "after": after}
		if err := p.graphql(ctx, threadsQuery, vars, &page); err != nil {
			return nil, err
		}
		rt := page.Repository.PullRequest.ReviewThreads
		for _, n := range rt.Nodes {
			if len(n.Comments.Nodes) > 0 {
				out = append(out, reviewThread{n.ID, n.Comments.Nodes[0].DatabaseID, n.IsResolved})
			}
		}
		if !rt.PageInfo.HasNextPage {
			break
		}
		after = rt.PageInfo.EndCursor
	}
	return out, nil
}

// resolvedRoots returns the REST IDs of root comments whose thread is
// resolved.
func (p *Provider) resolvedRoots(ctx context.Context, ref forge.ChangeRef) (map[int64]bool, error) {
	ts, err := p.reviewThreads(ctx, ref)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, t := range ts {
		if t.resolved {
			out[t.rootID] = true
		}
	}
	return out, nil
}

// SetResolved implements forge.ThreadResolver via GraphQL
// (resolveReviewThread / unresolveReviewThread).
func (p *Provider) SetResolved(ctx context.Context, ref forge.ChangeRef, t forge.Thread, resolved bool) error {
	root, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		return fmt.Errorf("thread id %q: %w", t.ID, err)
	}
	ts, err := p.reviewThreads(ctx, ref)
	if err != nil {
		return err
	}
	node := ""
	for _, rt := range ts {
		if rt.rootID == root {
			node = rt.nodeID
		}
	}
	if node == "" {
		return fmt.Errorf("thread %s not found", t.ID)
	}
	mutation := "unresolveReviewThread"
	if resolved {
		mutation = "resolveReviewThread"
	}
	q := fmt.Sprintf(`mutation($id: ID!) { %s(input: {threadId: $id}) { thread { isResolved } } }`, mutation)
	var out map[string]any
	return p.graphql(ctx, q, map[string]any{"id": node}, &out)
}
