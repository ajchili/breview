package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLoadMissingFileIsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Accounts) != 0 {
		t.Fatalf("want no accounts, got %v", c.Accounts)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	in := &Config{
		Accounts: []Account{
			{Name: "work-gh", Kind: GitHub, Host: "github.com", Username: "me"},
			{Name: "home-gitea", Kind: Gitea, Host: "git.home.lan", APIURL: "https://git.home.lan/api/v1"},
		},
		Repos: map[string]RepoOptions{"git.home.lan/team/docs": {Collapse: []string{}}},
	}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 && runtime.GOOS != "windows" { // Windows has no Unix modes
		t.Errorf("config perms = %o, want 600", perm)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch:\n in: %+v\nout: %+v", in, out)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		acct Account
		want string // substring of error; "" means valid
	}{
		{"ok", Account{Name: "a", Kind: GitHub, Host: "github.com"}, ""},
		{"bad kind", Account{Name: "a", Kind: "bitbucket", Host: "x"}, "kind"},
		{"no host", Account{Name: "a", Kind: GitLab}, "host is required"},
		{"host with path", Account{Name: "a", Kind: GitLab, Host: "x.com/gitlab"}, "bare hostname"},
		{"bad name", Account{Name: "a b", Kind: GitHub, Host: "github.com"}, "account name"},
		{"bad api url", Account{Name: "a", Kind: Gitea, Host: "x", APIURL: "x/api"}, "api_url"},
		{"gh ok", Account{Name: "a", Kind: GitHub, Host: "github.com", Auth: AuthGH, GHUser: "me"}, ""},
		{"gh on gitlab", Account{Name: "a", Kind: GitLab, Host: "g", Auth: AuthGH}, "only works for github"},
		{"gh and command", Account{Name: "a", Kind: GitHub, Host: "g", Auth: AuthGH, TokenCommand: "x"}, "not both"},
		{"unknown auth", Account{Name: "a", Kind: GitHub, Host: "g", Auth: "oauth"}, "not supported"},
		{"gh_user without gh", Account{Name: "a", Kind: GitHub, Host: "g", GHUser: "me"}, "gh_user"},
		{"glab ok", Account{Name: "a", Kind: GitLab, Host: "gitlab.com", Auth: AuthGlab}, ""},
		{"glab on github", Account{Name: "a", Kind: GitHub, Host: "g", Auth: AuthGlab}, "only works for gitlab"},
		{"glab and command", Account{Name: "a", Kind: GitLab, Host: "g", Auth: AuthGlab, TokenCommand: "x"}, "can't be combined"},
		{"command ok", Account{Name: "a", Kind: GitLab, Host: "g", TokenCommand: "glab config get token"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAccount(tt.acct)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want containing %q", err, tt.want)
			}
		})
	}

	dup := &Config{Accounts: []Account{
		{Name: "a", Kind: GitHub, Host: "github.com"},
		{Name: "a", Kind: GitLab, Host: "gitlab.com"},
	}}
	if err := dup.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("want duplicate error, got %v", err)
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("accounts:\n  - name: x\n    kind: svn\n    host: h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("want error for invalid kind")
	}
}

func TestAPIBaseURL(t *testing.T) {
	tests := []struct {
		acct Account
		want string
	}{
		{Account{Kind: GitHub, Host: "github.com"}, "https://api.github.com"},
		{Account{Kind: GitHub, Host: "ghe.corp"}, "https://ghe.corp/api/v3"},
		{Account{Kind: GitLab, Host: "gitlab.com"}, "https://gitlab.com/api/v4"},
		{Account{Kind: Gitea, Host: "git.home.lan"}, "https://git.home.lan/api/v1"},
		{Account{Kind: Gitea, Host: "x", APIURL: "http://x:3000/api/v1/"}, "http://x:3000/api/v1"},
	}
	for _, tt := range tests {
		if got := tt.acct.APIBaseURL(); got != tt.want {
			t.Errorf("%+v: got %q, want %q", tt.acct, got, tt.want)
		}
	}
}

func TestCollapsePatterns(t *testing.T) {
	c := &Config{}
	if got := c.CollapsePatterns("h/o/r"); !reflect.DeepEqual(got, DefaultCollapse) {
		t.Errorf("unset config should use defaults")
	}

	c.Review.Collapse = []string{"**/*.txt"}
	if got := c.CollapsePatterns("h/o/r"); !reflect.DeepEqual(got, []string{"**/*.txt"}) {
		t.Errorf("global override ignored: %v", got)
	}

	c.Repos = map[string]RepoOptions{"h/o/docs": {Collapse: []string{}}}
	if got := c.CollapsePatterns("h/o/docs"); got == nil || len(got) != 0 {
		t.Errorf("per-repo empty list should collapse nothing, got %v", got)
	}
	if got := c.CollapsePatterns("h/o/r"); !reflect.DeepEqual(got, []string{"**/*.txt"}) {
		t.Errorf("other repos should keep global setting, got %v", got)
	}
}

func TestExplicitEmptyCollapseSurvivesLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("accounts: []\nrepos:\n  h/o/docs:\n    collapse: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.CollapsePatterns("h/o/docs"); got == nil || len(got) != 0 {
		t.Fatalf("want explicit empty list, got %#v", got)
	}
}

func TestCollapsedDefaults(t *testing.T) {
	for path, want := range map[string]bool{
		"README.md":                   true,
		"docs/guide/intro.mdx":        true,
		"internal/cli/auth_test.go":   true,
		"web/src/app.test.tsx":        true,
		"web/src/app.spec.ts":         true,
		"pkg/test_utils.py":           true,
		"pkg/utils_test.py":           true,
		"web/__tests__/x.js":          true,
		"tests/integration/run.sh":    true,
		"internal/x/testdata/in.json": true,
		"go.sum":                      true,
		"web/package-lock.json":       true,
		"Cargo.lock":                  true,
		"flake.lock":                  true,
		"internal/cli/auth.go":        false,
		"cmd/breview/main.go":         false,
		"go.mod":                      false,
		"web/src/latest.ts":           false,
		"internal/testing_helpers.go": false,
	} {
		if got := Collapsed(DefaultCollapse, path); got != want {
			t.Errorf("Collapsed(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestValidateUI(t *testing.T) {
	known := func(s string) bool { return s == "dracula" }
	for _, u := range []UI{{}, {Theme: "auto"}, {Theme: "dark", Syntax: "dracula"}, {Theme: "light"}} {
		if err := ValidateUI(u, known); err != nil {
			t.Errorf("%+v: %v", u, err)
		}
	}
	if err := ValidateUI(UI{Theme: "solarized"}, known); err == nil || !strings.Contains(err.Error(), "auto, dark or light") {
		t.Errorf("bad theme: %v", err)
	}
	if err := ValidateUI(UI{Syntax: "nope"}, known); err == nil || !strings.Contains(err.Error(), "not a known style") {
		t.Errorf("bad syntax: %v", err)
	}
}

func TestUIRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte("ui:\n  theme: light\n  syntax: dracula\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || c.UI.Theme != "light" || c.UI.Syntax != "dracula" {
		t.Errorf("c = %+v, err = %v", c.UI, err)
	}
}

func TestAgentCommandListOrString(t *testing.T) {
	for in, want := range map[string]string{
		"agent:\n  command: opencode --model x\n":      "opencode|--model|x",
		"agent:\n  command: [claude, --model, opus]\n": "claude|--model|opus",
	} {
		var c Config
		if err := yaml.Unmarshal([]byte(in), &c); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got := strings.Join(c.Agent.Command, "|"); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
