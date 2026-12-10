package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// fakeServer answers with the scripted statuses in order (then 200).
func fakeServer(t *testing.T, script ...func(w http.ResponseWriter)) (*httptest.Server, *atomic.Int32, *[]string) {
	t.Helper()
	var n atomic.Int32
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		i := int(n.Add(1)) - 1
		if i < len(script) {
			script[i](w)
			return
		}
		fmt.Fprint(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &bodies
}

func status(code int, headers ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(code)
	}
}

func client(srv *httptest.Server, slept *[]time.Duration) *http.Client {
	c := Client(srv.Client(), "work", "Run `gh auth refresh`.")
	tr := c.Transport.(*Transport)
	tr.Now = func() time.Time { return t0 }
	tr.Sleep = func(_ context.Context, d time.Duration) error { *slept = append(*slept, d); return nil }
	return c
}

func TestUnauthorizedBecomesAuthError(t *testing.T) {
	srv, _, _ := fakeServer(t, status(401))
	var slept []time.Duration
	_, err := client(srv, &slept).Get(srv.URL)
	var ae *AuthError
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "work: the token was rejected") || !strings.Contains(err.Error(), "gh auth refresh") {
		t.Errorf("err = %v", err)
	}
}

func TestRateLimitWaitsThenRetriesEvenPOST(t *testing.T) {
	srv, n, bodies := fakeServer(t, status(429, "Retry-After", "7"))
	var slept []time.Duration
	resp, err := client(srv, &slept).Post(srv.URL, "application/json", strings.NewReader(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if n.Load() != 2 || fmt.Sprint(slept) != "[7s]" {
		t.Errorf("requests=%d slept=%v", n.Load(), slept)
	}
	if (*bodies)[1] != `{"x":1}` {
		t.Errorf("retried body = %q", (*bodies)[1])
	}
}

func TestGitHubPrimaryLimitUsesReset(t *testing.T) {
	reset := strconv.FormatInt(t0.Add(20*time.Second).Unix(), 10)
	srv, _, _ := fakeServer(t, status(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", reset))
	var slept []time.Duration
	resp, err := client(srv, &slept).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if fmt.Sprint(slept) != "[21s]" {
		t.Errorf("slept = %v", slept)
	}
}

func TestLongRateLimitIsAnError(t *testing.T) {
	reset := strconv.FormatInt(t0.Add(30*time.Minute).Unix(), 10)
	srv, n, _ := fakeServer(t, status(429, "RateLimit-Reset", reset))
	var slept []time.Duration
	_, err := client(srv, &slept).Get(srv.URL)
	var rl *RateLimitError
	if !errors.As(err, &rl) || !strings.Contains(err.Error(), "rate limited by the forge until") || !strings.Contains(err.Error(), "30m") {
		t.Errorf("err = %v", err)
	}
	if n.Load() != 1 || len(slept) != 0 {
		t.Error("should not wait half an hour")
	}
}

func TestPlainForbiddenIsNotRateLimit(t *testing.T) {
	srv, n, _ := fakeServer(t, status(403))
	var slept []time.Duration
	resp, err := client(srv, &slept).Get(srv.URL)
	if err != nil || resp.StatusCode != 403 || n.Load() != 1 {
		t.Errorf("resp=%v err=%v n=%d", resp, err, n.Load())
	}
}

func TestServerErrorsRetriedOnlyForReads(t *testing.T) {
	srv, n, _ := fakeServer(t, status(503), status(502))
	var slept []time.Duration
	resp, err := client(srv, &slept).Get(srv.URL)
	if err != nil || resp.StatusCode != 200 || n.Load() != 3 || fmt.Sprint(slept) != "[1s 2s]" {
		t.Errorf("GET: resp=%v err=%v n=%d slept=%v", resp, err, n.Load(), slept)
	}

	srv2, n2, _ := fakeServer(t, status(503))
	resp, err = client(srv2, &slept).Post(srv2.URL, "application/json", strings.NewReader("{}"))
	if err != nil || resp.StatusCode != 503 || n2.Load() != 1 {
		t.Errorf("POST must not be retried: resp=%v err=%v n=%d", resp, err, n2.Load())
	}
}

func TestRetriesAreBounded(t *testing.T) {
	srv, n, _ := fakeServer(t, status(503), status(503), status(503), status(503), status(503))
	var slept []time.Duration
	resp, err := client(srv, &slept).Get(srv.URL)
	if err != nil || resp.StatusCode != 503 || n.Load() != 4 {
		t.Errorf("resp=%v err=%v n=%d", resp, err, n.Load())
	}
}

func TestCancelStopsWaiting(t *testing.T) {
	srv, _, _ := fakeServer(t, status(429, "Retry-After", "30"))
	c := Client(srv.Client(), "work", "")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	start := time.Now()
	_, err := c.Do(req)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("err=%v after %v", err, time.Since(start))
	}
}
