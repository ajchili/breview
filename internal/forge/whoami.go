// Package forge holds the cross-forge abstraction. For now it only verifies
// tokens; the Provider interface arrives with the inbox milestone.
package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/ajchili/breview/internal/config"
)

// Whoami calls the forge's "current user" endpoint and returns the username,
// confirming that the token is valid for that account.
func Whoami(ctx context.Context, client *http.Client, a config.Account, token string) (string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.APIBaseURL()+"/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	switch a.Kind {
	case config.GitHub:
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	case config.GitLab:
		if a.Auth == config.AuthGlab { // may be an OAuth token, which needs Bearer
			req.Header.Set("Authorization", "Bearer "+token)
		} else {
			req.Header.Set("PRIVATE-TOKEN", token)
		}
	case config.Gitea:
		req.Header.Set("Authorization", "token "+token)
	default:
		return "", fmt.Errorf("unsupported forge kind %q", a.Kind)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("contact %s: %w", a.Host, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read response from %s: %w", a.Host, err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return "", fmt.Errorf("%s rejected the token (HTTP %d)", a.Host, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("%s returned HTTP %d for %s", a.Host, resp.StatusCode, req.URL)
	}

	// GitHub and Gitea use "login"; GitLab uses "username".
	var u struct {
		Login    string `json:"login"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(body, &u); err != nil {
		return "", fmt.Errorf("decode user from %s: %w", a.Host, err)
	}
	name := u.Login
	if a.Kind == config.GitLab {
		name = u.Username
	}
	if name == "" {
		return "", fmt.Errorf("%s returned no username for this token", a.Host)
	}
	return name, nil
}
