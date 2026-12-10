// Package auth stores and resolves per-account API tokens.
//
// Tokens live in the OS keyring under service "breview", keyed by account
// name. An environment variable BREVIEW_TOKEN_<NAME> takes precedence, which
// covers CI and headless Linux machines without a Secret Service.
package auth

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

const service = "breview"

// Source says where a token was found.
type Source string

// Token sources.
const (
	SourceEnv     Source = "env"
	SourceKeyring Source = "keyring"
	SourceNone    Source = "none"
)

// ErrNotFound means no token is stored for the account.
var ErrNotFound = errors.New("no token found")

// Store is the keyring operations breview needs. It exists so tests can
// substitute an in-memory store.
type Store interface {
	Get(account string) (string, error)
	Set(account, token string) error
	Delete(account string) error
}

// Keyring is the OS keyring store.
type Keyring struct{}

// Get returns the stored token or ErrNotFound.
func (Keyring) Get(account string) (string, error) {
	t, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	return t, err
}

// Set stores the token.
func (Keyring) Set(account, token string) error {
	return keyring.Set(service, account, token)
}

// Delete removes the token. A missing token is not an error.
func (Keyring) Delete(account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// EnvVar returns the environment variable name checked for an account's
// token, e.g. "work-gh" → "BREVIEW_TOKEN_WORK_GH".
func EnvVar(account string) string {
	var b strings.Builder
	b.WriteString("BREVIEW_TOKEN_")
	for _, r := range strings.ToUpper(account) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Resolver finds tokens, checking the environment before the store.
type Resolver struct {
	Store  Store
	Getenv func(string) string // defaults to os.Getenv
}

// Token returns the account's token and where it came from.
func (r Resolver) Token(account string) (string, Source, error) {
	getenv := r.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if t := strings.TrimSpace(getenv(EnvVar(account))); t != "" {
		return t, SourceEnv, nil
	}
	t, err := r.Store.Get(account)
	if errors.Is(err, ErrNotFound) {
		return "", SourceNone, fmt.Errorf("%w for account %q: run `breview auth add %s` or set %s", ErrNotFound, account, account, EnvVar(account))
	}
	if err != nil {
		return "", SourceNone, fmt.Errorf("read keyring for account %q (set %s if no keyring is available): %w", account, EnvVar(account), err)
	}
	return t, SourceKeyring, nil
}
