package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/auth"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/tui"
	tuiinbox "github.com/ajchili/breview/internal/tui/inbox"
)

type memStore map[string]string

func (m memStore) Get(a string) (string, error) {
	t, ok := m[a]
	if !ok {
		return "", auth.ErrNotFound
	}
	return t, nil
}
func (m memStore) Set(a, t string) error { m[a] = t; return nil }
func (m memStore) Delete(a string) error { delete(m, a); return nil }

type harness struct {
	t         *testing.T
	store     memStore
	env       map[string]string
	cfg       string
	token     string
	server    *httptest.Server
	ran       []string // commands run via Deps.Run
	runOut    string
	runErr    error
	tuiOpts   *tuiinbox.Options
	providers map[string]forge.Provider
}

func newHarness(t *testing.T) *harness {
	h := &harness{
		t:     t,
		store: memStore{},
		env:   map[string]string{},
		cfg:   filepath.Join(t.TempDir(), "config.yaml"),
		token: "good",
	}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "token good" && a != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/repos/issues/search" {
			w.Write([]byte(`[{"number":4,"title":"Hello","repository":{"full_name":"team/app"},"user":{"login":"bob"}}]`))
			return
		}
		w.Write([]byte(`{"login":"kirin","username":"kirin"}`))
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *harness) run(args ...string) (string, string, error) {
	var out, errb bytes.Buffer
	deps := Deps{
		Store:      h.store,
		Getenv:     func(k string) string { return h.env[k] },
		HTTPClient: h.server.Client(),
		Stdin:      strings.NewReader(""),
		Stdout:     &out,
		Stderr:     &errb,
		ReadToken:  func(string) (string, error) { return h.token, nil },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			h.ran = append(h.ran, strings.Join(append([]string{name}, args...), " "))
			return []byte(h.runOut), h.runErr
		},
		RunInput: func(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
			h.ran = append(h.ran, strings.Join(append([]string{name}, args...), " ")+" <<"+stdin)
			return []byte(h.runOut), h.runErr
		},
		RunTUI: func(opts tui.Options) error {
			h.tuiOpts = &opts.Inbox
			h.providers = opts.Providers
			return nil
		},
	}
	cmd := NewRootCmd(deps)
	cmd.SetArgs(append([]string{"--config", h.cfg}, args...))
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func (h *harness) addGitea(name string) {
	h.t.Helper()
	if _, _, err := h.run("auth", "add", name, "--kind", "gitea", "--host", "git.home.lan", "--api-url", h.server.URL); err != nil {
		h.t.Fatalf("auth add: %v", err)
	}
}

func TestAuthAddStoresTokenAndConfig(t *testing.T) {
	h := newHarness(t)
	out, _, err := h.run("auth", "add", "home-gitea", "--kind", "gitea", "--host", "git.home.lan", "--api-url", h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "as kirin") {
		t.Errorf("output = %q", out)
	}
	if h.store["home-gitea"] != "good" {
		t.Errorf("token not stored: %v", h.store)
	}
	c, err := config.Load(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := c.Account("home-gitea")
	if !ok || a.Username != "kirin" || a.Kind != config.Gitea {
		t.Fatalf("account = %+v", a)
	}
}

func TestAuthAddBadTokenSavesNothing(t *testing.T) {
	h := newHarness(t)
	h.token = "bad"
	_, _, err := h.run("auth", "add", "x", "--kind", "gitea", "--host", "h", "--api-url", h.server.URL)
	if err == nil || !strings.Contains(err.Error(), "token check failed") {
		t.Fatalf("err = %v", err)
	}
	if len(h.store) != 0 {
		t.Errorf("token stored despite failure")
	}
	c, _ := config.Load(h.cfg)
	if len(c.Accounts) != 0 {
		t.Errorf("account saved despite failure")
	}
}

func TestAuthAddRequiresKindForNewAccount(t *testing.T) {
	h := newHarness(t)
	_, _, err := h.run("auth", "add", "x")
	if err == nil || !strings.Contains(err.Error(), "--kind is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthAddReauthExisting(t *testing.T) {
	h := newHarness(t)
	h.addGitea("g")
	h.store["g"] = "stale"
	if _, _, err := h.run("auth", "add", "g"); err != nil {
		t.Fatal(err)
	}
	if h.store["g"] != "good" {
		t.Errorf("token not replaced")
	}
	if _, _, err := h.run("auth", "add", "g", "--host", "other"); err == nil {
		t.Errorf("changing host of an existing account should fail")
	}
}

func TestAuthListShowsTokenSource(t *testing.T) {
	h := newHarness(t)
	h.addGitea("a")
	h.addGitea("b")
	delete(h.store, "b")
	h.env[auth.EnvVar("b")] = "t"
	h.addGitea("c")
	delete(h.store, "c")

	out, _, err := h.run("auth", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a     gitea", "keyring", "env", "missing", "kirin"} {
		if !strings.Contains(out, want) {
			t.Errorf("list output missing %q:\n%s", want, out)
		}
	}
}

func TestAuthRemove(t *testing.T) {
	h := newHarness(t)
	h.addGitea("a")
	h.env[auth.EnvVar("a")] = "t"
	out, errOut, err := h.run("auth", "remove", "a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Removed") || !strings.Contains(errOut, "BREVIEW_TOKEN_A") {
		t.Errorf("out=%q err=%q", out, errOut)
	}
	if _, ok := h.store["a"]; ok {
		t.Errorf("token not deleted")
	}
	c, _ := config.Load(h.cfg)
	if len(c.Accounts) != 0 {
		t.Errorf("account not removed")
	}
	if _, _, err := h.run("auth", "remove", "a"); err == nil {
		t.Errorf("removing a missing account should fail")
	}
}

// failDeleteStore fails Delete, proving keyring-free accounts never touch it.
type failDeleteStore struct{ memStore }

func (failDeleteStore) Delete(string) error { return errors.New("no keyring") }

func TestAuthAddWithGH(t *testing.T) {
	h := newHarness(t)
	h.runOut = "good\n"
	out, _, err := h.run("auth", "add", "work-gh", "--gh", "--gh-user", "kirin2", "--api-url", h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "as kirin via gh") {
		t.Errorf("out = %q", out)
	}
	if len(h.ran) != 1 || h.ran[0] != "gh auth token --hostname github.com --user kirin2" {
		t.Errorf("ran %v", h.ran)
	}
	if len(h.store) != 0 {
		t.Errorf("gh accounts must not write the keyring: %v", h.store)
	}
	c, _ := config.Load(h.cfg)
	a, _ := c.Account("work-gh")
	if a.Kind != config.GitHub || a.Auth != config.AuthGH || a.GHUser != "kirin2" || a.Username != "kirin" {
		t.Errorf("account = %+v", a)
	}

	// Re-check without flags uses gh again rather than prompting.
	h.token = "should-not-be-used"
	if _, _, err := h.run("auth", "add", "work-gh"); err != nil {
		t.Fatal(err)
	}
	if len(h.ran) != 2 || len(h.store) != 0 {
		t.Errorf("re-check: ran %v, store %v", h.ran, h.store)
	}

	out, _, err = h.run("auth", "list")
	if err != nil || !strings.Contains(out, "gh") {
		t.Errorf("list: %q %v", out, err)
	}
}

func TestAuthAddWithGHLoggedOut(t *testing.T) {
	h := newHarness(t)
	h.runErr = errors.New("exit status 1: not logged in")
	_, _, err := h.run("auth", "add", "work-gh", "--gh")
	if err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("err = %v", err)
	}
	c, _ := config.Load(h.cfg)
	if len(c.Accounts) != 0 {
		t.Error("nothing should be saved")
	}
}

func TestAuthAddWithTokenCommand(t *testing.T) {
	h := newHarness(t)
	h.runOut = "good"
	_, _, err := h.run("auth", "add", "g", "--kind", "gitea", "--host", "h", "--api-url", h.server.URL, "--token-command", "pass show gitea")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.ran) != 1 || !strings.HasSuffix(h.ran[0], "pass show gitea") || len(h.store) != 0 {
		t.Errorf("ran %v store %v", h.ran, h.store)
	}
	c, _ := config.Load(h.cfg)
	if a, _ := c.Account("g"); a.TokenCommand != "pass show gitea" {
		t.Errorf("account = %+v", a)
	}
}

func TestAuthAddFlagValidation(t *testing.T) {
	h := newHarness(t)
	if _, _, err := h.run("auth", "add", "x", "--gh", "--token-command", "y"); err == nil {
		t.Error("--gh and --token-command together should fail")
	}
	if _, _, err := h.run("auth", "add", "x", "--kind", "gitlab", "--host", "g", "--gh"); err == nil {
		t.Error("--gh on gitlab should fail")
	}
	if _, _, err := h.run("auth", "add", "x", "--kind", "github", "--gh-user", "me"); err == nil {
		t.Error("--gh-user without --gh should fail")
	}
}

func TestAuthRemoveGHSkipsKeyring(t *testing.T) {
	h := newHarness(t)
	h.runOut = "good"
	if _, _, err := h.run("auth", "add", "work-gh", "--gh", "--api-url", h.server.URL); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := NewRootCmd(Deps{
		Store:  failDeleteStore{memStore{}},
		Getenv: func(string) string { return "" },
		Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
	})
	cmd.SetArgs([]string{"--config", h.cfg, "auth", "remove", "work-gh"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("remove should not touch the keyring: %v", err)
	}
}

func TestRootLaunchesTUIWithWorkingFetch(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newHarness(t)
	h.addGitea("home")
	h.addGitea("broken")
	delete(h.store, "broken") // no token → per-account error, not a crash

	if _, _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if h.tuiOpts == nil {
		t.Fatal("TUI not launched")
	}
	snap := h.tuiOpts.Fetch(context.Background())
	if len(snap.Results) != 2 {
		t.Fatalf("results = %+v", snap.Results)
	}
	if items := snap.Results[0].Items; len(items) != 1 || items[0].Ref.String() != "team/app#4" {
		t.Errorf("home items = %+v (err %q)", items, snap.Results[0].Err)
	}
	if !strings.Contains(snap.Results[1].Err, "no token") {
		t.Errorf("broken err = %q", snap.Results[1].Err)
	}
	if err := h.tuiOpts.SaveCache(snap); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.providers["home"]; !ok || len(h.providers) != 2 {
		t.Errorf("providers = %v", h.providers)
	}
}

func TestRootWithoutAccountsPrintsHint(t *testing.T) {
	h := newHarness(t)
	out, _, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "breview auth add") {
		t.Errorf("out = %q", out)
	}
}

func TestAuthAddWithGlab(t *testing.T) {
	h := newHarness(t)
	h.runOut = "username=oauth2\npassword=good\npassword_expiry_utc=4102444800\n"
	out, _, err := h.run("auth", "add", "work-gl", "--glab", "--api-url", h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "gitlab.com as kirin via glab") {
		t.Errorf("out = %q", out)
	}
	if len(h.ran) != 1 || h.ran[0] != "glab auth git-credential get <<protocol=https\nhost=gitlab.com\n\n" {
		t.Errorf("ran %q", h.ran)
	}
	if len(h.store) != 0 {
		t.Errorf("glab accounts must not write the keyring: %v", h.store)
	}
	c, _ := config.Load(h.cfg)
	a, _ := c.Account("work-gl")
	if a.Kind != config.GitLab || a.Host != "gitlab.com" || a.Auth != config.AuthGlab {
		t.Errorf("account = %+v", a)
	}
	if _, _, err := h.run("auth", "add", "x", "--glab", "--gh"); err == nil {
		t.Error("--glab and --gh together should fail")
	}
}
