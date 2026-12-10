package forge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/config"
)

func TestWhoami(t *testing.T) {
	tests := []struct {
		kind       config.Kind
		auth       string
		wantHeader string
		wantValue  string
		body       string
	}{
		{config.GitHub, "", "Authorization", "Bearer tok", `{"login":"octo"}`},
		{config.GitLab, "", "Private-Token", "tok", `{"username":"octo","login":"ignored"}`},
		{config.GitLab, config.AuthGlab, "Authorization", "Bearer tok", `{"username":"octo"}`},
		{config.Gitea, "", "Authorization", "token tok", `{"login":"octo"}`},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind)+tt.auth, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/user" {
					t.Errorf("path = %s", r.URL.Path)
				}
				if got := r.Header.Get(tt.wantHeader); got != tt.wantValue {
					t.Errorf("%s = %q, want %q", tt.wantHeader, got, tt.wantValue)
				}
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			a := config.Account{Name: "x", Kind: tt.kind, Auth: tt.auth, Host: "h", APIURL: srv.URL + "/api"}
			got, err := Whoami(context.Background(), srv.Client(), a, "tok")
			if err != nil {
				t.Fatal(err)
			}
			if got != "octo" {
				t.Fatalf("user = %q", got)
			}
		})
	}
}

func TestWhoamiRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	a := config.Account{Name: "x", Kind: config.Gitea, Host: "h", APIURL: srv.URL}
	_, err := Whoami(context.Background(), srv.Client(), a, "bad")
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("want rejection error, got %v", err)
	}
}
