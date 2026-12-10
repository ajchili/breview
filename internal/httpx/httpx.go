// Package httpx wraps forge HTTP traffic with rate-limit waits, retries
// of transient failures, and readable errors for rejected tokens.
//
//   - Rate limits (429, or GitHub's 403 with no requests left) are waited
//     out when the reset is near (MaxWait), for any method: the forge
//     rejected the request without acting on it. Longer waits return a
//     *RateLimitError saying when to come back.
//   - 502/503/504 and network errors are retried with backoff, but only
//     for reads: retrying a POST could, say, post a review twice.
//   - 401 becomes an *AuthError with a hint for how to fix that account's
//     token.
package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// AuthError means the forge rejected the account's token.
type AuthError struct {
	Account string
	Hint    string
}

func (e *AuthError) Error() string {
	msg := fmt.Sprintf("%s: the token was rejected (HTTP 401); it may have expired or been revoked", e.Account)
	if e.Hint != "" {
		msg += ". " + e.Hint
	}
	return msg
}

// RateLimitError means the forge's rate limit is exhausted until Reset.
type RateLimitError struct {
	Account string
	Reset   time.Time
	now     time.Time
}

func (e *RateLimitError) Error() string {
	wait := e.Reset.Sub(e.now).Round(time.Minute)
	if wait < time.Minute {
		return fmt.Sprintf("%s: rate limited by the forge; try again shortly", e.Account)
	}
	return fmt.Sprintf("%s: rate limited by the forge until %s (in %s)", e.Account, e.Reset.Local().Format("15:04"), wait)
}

// Transport is an http.RoundTripper adding the behaviour above.
type Transport struct {
	Base    http.RoundTripper // default http.DefaultTransport
	Account string
	// AuthHint tells the user how to fix a rejected token.
	AuthHint string
	// MaxWait is the longest rate-limit wait done silently (default 60s).
	MaxWait time.Duration
	// Retries bounds retries of one request (default 3).
	Retries int

	// For tests.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// Client returns a copy of base (or a new client) using a Transport.
func Client(base *http.Client, account, authHint string) *http.Client {
	c := &http.Client{}
	if base != nil {
		*c = *base
	}
	c.Transport = &Transport{Base: c.Transport, Account: account, AuthHint: authHint}
	return c
}

func (t *Transport) base() http.RoundTripper {
	if t.Base != nil {
		return t.Base
	}
	return http.DefaultTransport
}

func (t *Transport) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Transport) sleep(ctx context.Context, d time.Duration) error {
	if t.Sleep != nil {
		return t.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func idempotent(m string) bool { return m == http.MethodGet || m == http.MethodHead }

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	retries, maxWait := t.Retries, t.MaxWait
	if retries == 0 {
		retries = 3
	}
	if maxWait == 0 {
		maxWait = time.Minute
	}
	for attempt := 0; ; attempt++ {
		r := req
		if attempt > 0 {
			// Requests with a body can only be resent if it can be rewound.
			if req.Body != nil && req.Body != http.NoBody {
				if req.GetBody == nil {
					return nil, errors.New("cannot retry request: body not rewindable")
				}
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				r = req.Clone(req.Context())
				r.Body = body
			}
		}
		resp, err := t.base().RoundTrip(r)
		backoff := time.Duration(1<<attempt) * time.Second
		if err != nil {
			if !idempotent(req.Method) || attempt >= retries || req.Context().Err() != nil {
				return nil, err
			}
			if serr := t.sleep(req.Context(), backoff); serr != nil {
				return nil, err
			}
			continue
		}

		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			drain(resp)
			return nil, &AuthError{Account: t.Account, Hint: t.AuthHint}

		case rateLimited(resp):
			wait, reset := t.rateLimitWait(resp)
			if wait > maxWait || attempt >= retries {
				drain(resp)
				return nil, &RateLimitError{Account: t.Account, Reset: reset, now: t.now()}
			}
			drain(resp)
			if err := t.sleep(req.Context(), wait); err != nil {
				return nil, err
			}
			continue

		case idempotent(req.Method) && attempt < retries &&
			(resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout):
			drain(resp)
			if err := t.sleep(req.Context(), backoff); err != nil {
				return nil, err
			}
			continue
		}
		return resp, nil
	}
}

// rateLimited recognises rate-limit responses: 429 everywhere, and
// GitHub's 403s (primary: no requests remaining; secondary: Retry-After).
func rateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	}
	return false
}

// rateLimitWait reads how long to wait from Retry-After (seconds), or a
// reset timestamp (GitHub X-RateLimit-Reset, GitLab RateLimit-Reset).
// Without either it waits a minute.
func (t *Transport) rateLimitWait(resp *http.Response) (time.Duration, time.Time) {
	now := t.now()
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
		d := time.Duration(s) * time.Second
		return d, now.Add(d)
	}
	for _, h := range []string{"X-RateLimit-Reset", "RateLimit-Reset"} {
		if v, err := strconv.ParseInt(resp.Header.Get(h), 10, 64); err == nil && v > 0 {
			reset := time.Unix(v, 0)
			return max(0, reset.Sub(now)) + time.Second, reset
		}
	}
	return time.Minute, now.Add(time.Minute)
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}
