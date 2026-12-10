package gitea

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
)

func TestListReviewRequested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/issues/search" {
			t.Errorf("path = %s", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("review_requested") != "true" || q.Get("type") != "pulls" || q.Get("state") != "open" {
			t.Errorf("query = %v", q)
		}
		if got := r.Header.Get("Authorization"); got != "token tok" {
			t.Errorf("auth = %q", got)
		}
		// Page 1 is full (50), page 2 has one more item.
		n := pageSize
		if q.Get("page") == "2" {
			n = 1
		}
		items := make([]map[string]any, n)
		for i := range items {
			items[i] = map[string]any{
				"number":       i + 1,
				"title":        "PR " + strconv.Itoa(i+1),
				"html_url":     "https://git.home.lan/team/app/pulls/" + strconv.Itoa(i+1),
				"user":         map[string]any{"login": "alice"},
				"repository":   map[string]any{"full_name": "team/app"},
				"pull_request": map[string]any{"draft": i == 0},
				"updated_at":   "2026-12-02T00:00:00Z",
			}
		}
		json.NewEncoder(w).Encode(items)
	}))
	defer srv.Close()

	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "git.home.lan", APIURL: srv.URL + "/api/v1"}
	got, err := New(acct, "tok", srv.Client()).ListReviewRequested(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != pageSize+1 {
		t.Fatalf("got %d items", len(got))
	}
	if got[0].Ref.String() != "team/app#1" || !got[0].Draft || got[0].Author != "alice" || got[0].Ref.Account != "home" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Draft {
		t.Errorf("second should not be draft")
	}
}

func TestListReviewRequestedHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"token is required"}`)
	}))
	defer srv.Close()
	acct := config.Account{Name: "home", Kind: config.Gitea, Host: "h", APIURL: srv.URL}
	_, err := New(acct, "bad", srv.Client()).ListReviewRequested(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}
