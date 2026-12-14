package localdiff

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// serveRepo builds o/r with a PR (refs/pull/7/head) and serves it over
// smart HTTP, requiring basic auth x-access-token:tok.
func serveRepo(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("git http-backend via CGI is not set up on Windows runners")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, work, "init", "-q", "-b", "main")
	write(t, filepath.Join(work, "a.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(work, "keep.txt"), "same\n")
	write(t, filepath.Join(work, "long.txt"), numbered(1, 20))
	git(t, work, "add", ".")
	git(t, work, "commit", "-qm", "base")
	git(t, work, "checkout", "-qb", "feature")
	write(t, filepath.Join(work, "a.txt"), "one\nTWO\nthree\n")
	write(t, filepath.Join(work, "long.txt"), numbered(1, 10)+"changed\n"+numbered(12, 20))
	write(t, filepath.Join(work, "big.json"), strings.Repeat("{\"k\":1}\n", 500))
	git(t, work, "add", ".")
	git(t, work, "commit", "-qm", "feature")
	// main moves on after the branch point: the diff must use the merge base.
	git(t, work, "checkout", "-q", "main")
	write(t, filepath.Join(work, "later.txt"), "on main only\n")
	git(t, work, "add", ".")
	git(t, work, "commit", "-qm", "later")

	srv := filepath.Join(root, "srv", "o", "r.git")
	git(t, root, "clone", "-q", "--bare", work, srv)
	git(t, srv, "update-ref", "refs/pull/7/head", "refs/heads/feature")
	git(t, srv, "branch", "-q", "-D", "feature") // only reachable through the PR ref
	git(t, srv, "config", "uploadpack.allowFilter", "true")
	git(t, srv, "config", "http.receivepack", "false")

	execPath := git(t, root, "--exec-path")
	backend := &cgi.Handler{
		Path: filepath.Join(execPath, "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + filepath.Join(root, "srv"), "GIT_HTTP_EXPORT_ALL=1"},
	}
	var requests atomic.Int32
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:tok"))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="t"`)
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		requests.Add(1)
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s, &requests
}

func TestDiffFetchesWithTokenAndUsesMergeBase(t *testing.T) {
	s, requests := serveRepo(t)
	c := &Cache{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}
	src := forge.CloneSource{URL: s.URL + "/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main",
		Username: "x-access-token", Token: "tok"}

	files, err := c.Diff(context.Background(), ref, src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]diff.File{}
	for _, f := range files {
		byPath[f.Path()] = f
	}
	if len(files) != 3 || byPath["a.txt"].Additions != 1 || byPath["big.json"].Additions != 500 {
		t.Fatalf("files = %+v", files)
	}
	if _, ok := byPath["later.txt"]; ok {
		t.Error("diff must be against the merge base, not main's tip")
	}
	if requests.Load() == 0 {
		t.Error("no authenticated requests reached the server")
	}

	// The clone is reused, and the token is not stored in it.
	cfg, err := os.ReadFile(filepath.Join(c.Dir, "gh", "o", "r.git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfg), "tok") || strings.Contains(string(cfg), "Authorization") {
		t.Errorf("token leaked into git config:\n%s", cfg)
	}
	if _, err := c.Diff(context.Background(), ref, src, Options{}); err != nil {
		t.Fatalf("second diff: %v", err)
	}
}

func TestDiffBadTokenFailsWithoutPrompting(t *testing.T) {
	s, _ := serveRepo(t)
	c := &Cache{Dir: t.TempDir()}
	src := forge.CloneSource{URL: s.URL + "/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main",
		Username: "x-access-token", Token: "wrong"}
	_, err := c.Diff(context.Background(), forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}, src, Options{})
	if err == nil || !strings.Contains(err.Error(), "fetch") {
		t.Errorf("err = %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestRepoDirStaysInside(t *testing.T) {
	c := &Cache{Dir: "/cache"}
	got := c.repoDir(forge.ChangeRef{Account: "../x", Repo: "../../etc/passwd"})
	if !strings.HasPrefix(got, filepath.Clean("/cache")+string(filepath.Separator)) || strings.Contains(got, "/../") {
		t.Errorf("repoDir = %s", got)
	}
}

func TestRejectsNonHTTPURL(t *testing.T) {
	c := &Cache{Dir: t.TempDir()}
	_, err := c.Diff(context.Background(), forge.ChangeRef{Repo: "o/r"}, forge.CloneSource{URL: "file:///etc"}, Options{})
	if err == nil {
		t.Error("file:// should be rejected")
	}
}

func numbered(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestDiffReusesCloneAtHeadAndShowsWholeFile(t *testing.T) {
	s, requests := serveRepo(t)
	c := &Cache{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}
	src := forge.CloneSource{URL: s.URL + "/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main",
		Username: "x-access-token", Token: "tok"}
	ctx := context.Background()
	if _, err := c.Diff(ctx, ref, src, Options{}); err != nil {
		t.Fatal(err)
	}
	head, err := exec.Command("git", "--git-dir", c.repoDir(ref), "rev-parse", "refs/breview/7/head").Output()
	if err != nil {
		t.Fatal(err)
	}
	src.HeadSHA = strings.TrimSpace(string(head))
	before := requests.Load()

	files, err := c.Diff(ctx, ref, src, Options{Paths: []string{"long.txt"}, Context: FullFile})
	if err != nil {
		t.Fatal(err)
	}
	if got := requests.Load(); got != before {
		t.Errorf("clone at the head commit still fetched (%d requests)", got-before)
	}
	if len(files) != 1 || files[0].Path() != "long.txt" || len(files[0].Hunks) != 1 {
		t.Fatalf("files = %+v", files)
	}
	if n := len(files[0].Hunks[0].Lines); n != 21 { // 19 unchanged, 1 removed, 1 added
		t.Errorf("whole file has %d lines, want 21", n)
	}

	// A moved head fetches again.
	src.HeadSHA = strings.Repeat("0", 40)
	if _, err := c.Diff(ctx, ref, src, Options{}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() == before {
		t.Error("a new head commit should fetch")
	}
}

func TestWorktreeChecksOutHeadAndWorksOffline(t *testing.T) {
	s, _ := serveRepo(t)
	root := t.TempDir()
	c := &Cache{Dir: filepath.Join(root, "repos")}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}
	src := forge.CloneSource{URL: s.URL + "/o/r.git", HeadRef: "refs/pull/7/head", BaseRef: "refs/heads/main",
		Username: "x-access-token", Token: "tok"}
	ctx := context.Background()

	dir, err := c.Worktree(ctx, ref, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "worktrees", "gh", "o", "r", "7"); dir != want {
		t.Errorf("dir = %s, want %s", dir, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err != nil {
		t.Errorf("head not checked out: %v", err)
	}
	// Without the token (as an agent would run it), the change's diff
	// still works: its blobs were fetched up front.
	cmd := exec.Command("git", "-c", "credential.helper=", "diff", "--stat", BaseRef(ref)+"...HEAD")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "a.txt") {
		t.Errorf("diff in worktree: %v\n%s", err, out)
	}

	// Reused, keeping local notes the agent may have written.
	note := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(note, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, err := c.Worktree(ctx, ref, src); err != nil || again != dir {
		t.Fatalf("again = %s, %v", again, err)
	}
	if _, err := os.Stat(note); err != nil {
		t.Error("untracked file lost on reuse")
	}

	// Deleted by hand: recreated.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Worktree(ctx, ref, src); err != nil {
		t.Fatalf("recreate: %v", err)
	}
}
