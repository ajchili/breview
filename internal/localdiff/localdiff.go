// Package localdiff computes change diffs with git, from bare clones cached
// under $XDG_CACHE_HOME/breview/repos. It is the fallback for files a
// forge's API won't return (too large).
//
// Clones are blobless partial clones: fetching a change downloads commits
// and trees, and `git diff` then fetches only the blobs it needs. Servers
// that don't support partial clone get a full fetch instead.
//
// The token reaches git through GIT_CONFIG_* environment variables as an
// HTTP header scoped to the clone URL's origin, so it never appears in
// the process list, on disk, or in git's credential helpers.
package localdiff

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// Cache holds the bare clones.
type Cache struct {
	Dir string
	// Git is the git binary. Defaults to "git" on PATH.
	Git string
}

// NewCache returns the cache at $XDG_CACHE_HOME/breview/repos (default
// ~/.cache/breview/repos on every platform, like the inbox cache).
func NewCache() (*Cache, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, ".cache")
	}
	return &Cache{Dir: filepath.Join(dir, "breview", "repos")}, nil
}

// repoDir maps a change to its clone: <Dir>/<account>/<repo>.git, with
// path elements sanitised so nothing escapes Dir.
func (c *Cache) repoDir(ref forge.ChangeRef) string {
	parts := []string{c.Dir, safe(ref.Account)}
	for _, p := range strings.Split(ref.Repo, "/") {
		parts = append(parts, safe(p))
	}
	parts[len(parts)-1] += ".git"
	return filepath.Join(parts...)
}

func safe(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r < ' ' {
			return '_'
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		return "_" + s
	}
	return s
}

// Options narrow a diff.
type Options struct {
	// Paths limits the diff to these paths (give both sides of a rename).
	Paths []string
	// Context is the number of unchanged lines around changes; 0 means
	// git's default (3). Use FullFile for whole files.
	Context int
}

// FullFile is a Context large enough to show whole files.
const FullFile = 1 << 30

// Diff fetches the change (unless the clone already has its head commit)
// and returns its diff against the merge base, which is what forges
// show.
func (c *Cache) Diff(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource, opts Options) ([]diff.File, error) {
	g, head, base, err := c.sync(ctx, ref, src)
	if err != nil {
		return nil, err
	}
	args := []string{"diff", "--no-color", "--no-ext-diff", "--find-renames"}
	if opts.Context > 0 {
		args = append(args, fmt.Sprintf("-U%d", opts.Context))
	}
	args = append(args, base+"..."+head)
	if len(opts.Paths) > 0 {
		args = append(append(args, "--"), opts.Paths...)
	}
	out, err := g.run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("diff %s: %w", ref, err)
	}
	return diff.ParseGitDiff(out)
}

// HeadRef and BaseRef name the refs a change is fetched into. Worktrees
// share them, so `git diff <BaseRef>...HEAD` there shows the change.
func HeadRef(ref forge.ChangeRef) string { return fmt.Sprintf("refs/breview/%d/head", ref.Number) }

// BaseRef names the ref a change's target branch is fetched into (see HeadRef).
func BaseRef(ref forge.ChangeRef) string { return fmt.Sprintf("refs/breview/%d/base", ref.Number) }

// sync makes sure the clone has the change's head and base commits.
func (c *Cache) sync(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource) (g gitRunner, head, base string, err error) {
	u, err := url.Parse(src.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return g, "", "", fmt.Errorf("unsupported clone URL %q", src.URL)
	}
	g = gitRunner{bin: c.Git, dir: c.repoDir(ref), env: authEnv(u, src)}
	if g.bin == "" {
		g.bin = "git"
	}
	if err := g.ensureRepo(ctx, src.URL); err != nil {
		return g, "", "", err
	}
	head, base = HeadRef(ref), BaseRef(ref)
	if !g.hasCommit(ctx, head, src.HeadSHA) || !g.hasCommit(ctx, base, "") {
		if err := g.fetch(ctx, ref, src, head, base); err != nil {
			return g, "", "", err
		}
	}
	return g, head, base, nil
}

// worktreeDir is <cache>/worktrees/<account>/<repo>/<number>, beside the
// clones.
func (c *Cache) worktreeDir(ref forge.ChangeRef) string {
	parts := []string{filepath.Dir(c.Dir), "worktrees", safe(ref.Account)}
	for _, p := range strings.Split(ref.Repo, "/") {
		parts = append(parts, safe(p))
	}
	return filepath.Join(append(parts, strconv.FormatInt(ref.Number, 10))...)
}

// Worktree returns a checkout of the change's head commit (detached),
// creating it or moving it to the latest head. Local edits in an existing
// checkout are kept; if they conflict with the new head, it fails rather
// than discard them.
//
// The clone is blobless, so the blobs of the change's files on both sides
// are fetched now (with the token): git commands run later in the
// checkout, without it, then work offline for the change.
func (c *Cache) Worktree(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource) (string, error) {
	g, head, base, err := c.sync(ctx, ref, src)
	if err != nil {
		return "", err
	}
	dir := c.worktreeDir(ref)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		wt := gitRunner{bin: g.bin, env: g.env, work: dir}
		if _, err := wt.run(ctx, "checkout", "--quiet", "--detach", head); err != nil {
			return "", fmt.Errorf("update the checkout in %s (it may have local changes): %w", dir, err)
		}
	} else {
		_, _ = g.run(ctx, "worktree", "prune") // forget checkouts deleted by hand
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return "", err
		}
		if _, err := g.run(ctx, "worktree", "add", "--quiet", "--detach", dir, head); err != nil {
			return "", fmt.Errorf("check out %s: %w", ref, err)
		}
	}
	if _, err := g.run(ctx, "diff", "--no-color", "--no-ext-diff", base+"..."+head); err != nil {
		return "", fmt.Errorf("fetch the files of %s: %w", ref, err)
	}
	return dir, nil
}

// hasCommit reports whether ref exists locally and, if want is set,
// points at that commit, so an up-to-date clone needs no network.
func (g gitRunner) hasCommit(ctx context.Context, ref, want string) bool {
	got, err := g.run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return false
	}
	return want == "" || strings.TrimSpace(got) == want
}

func (g gitRunner) fetch(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource, head, base string) error {
	refspecs := []string{"+" + src.HeadRef + ":" + head, "+" + src.BaseRef + ":" + base}
	fetch := append([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--filter=blob:none", "origin"}, refspecs...)
	if _, err := g.run(ctx, fetch...); err != nil {
		// Retry without the filter for servers lacking partial clone.
		full := append([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin"}, refspecs...)
		if _, err2 := g.run(ctx, full...); err2 != nil {
			return fmt.Errorf("fetch %s: %w", ref, err2)
		}
	}
	return nil
}

// authEnv builds the environment for git: the token as an HTTP header
// scoped to the clone URL's origin, no prompts, no credential helpers.
func authEnv(u *url.URL, src forge.CloneSource) []string {
	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "GIT_CONFIG_"), k == "GIT_ASKPASS", k == "SSH_ASKPASS", k == "GIT_DIR":
			continue // ours, or would prompt / redirect git
		}
		env = append(env, kv)
	}
	cfg := [][2]string{
		{"credential.helper", ""}, // no keychain lookups or popups
		{"core.askPass", ""},
	}
	if src.Token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte(src.Username + ":" + src.Token))
		origin := u.Scheme + "://" + u.Host + "/"
		cfg = append(cfg, [2]string{"http." + origin + ".extraHeader", "Authorization: Basic " + basic})
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(cfg)))
	for i, kv := range cfg {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return env
}

type gitRunner struct {
	bin, dir string
	// work runs commands in a worktree instead of against dir.
	work string
	env  []string
}

func (g gitRunner) run(ctx context.Context, args ...string) (string, error) {
	pre := []string{"--git-dir", g.dir}
	if g.work != "" {
		pre = []string{"-C", g.work}
	}
	cmd := exec.CommandContext(ctx, g.bin, append(pre, args...)...)
	cmd.Env = g.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return "", fmt.Errorf("git %s: %s", args[0], firstLines(msg, 3))
			}
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.String(), nil
}

// ensureRepo creates the bare clone on first use, configured for blobless
// partial fetches from origin, and keeps origin's URL current.
func (g gitRunner) ensureRepo(ctx context.Context, cloneURL string) error {
	if _, err := os.Stat(filepath.Join(g.dir, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(g.dir), 0o700); err != nil {
			return err
		}
		init := exec.CommandContext(ctx, g.bin, "init", "--quiet", "--bare", g.dir)
		init.Env = g.env
		if out, err := init.CombinedOutput(); err != nil {
			return fmt.Errorf("git init: %s", firstLines(strings.TrimSpace(string(out)), 3))
		}
	}
	for _, kv := range [][2]string{
		{"core.repositoryformatversion", "1"},
		{"extensions.partialClone", "origin"},
		{"remote.origin.url", cloneURL},
		{"remote.origin.promisor", "true"},
		{"remote.origin.partialclonefilter", "blob:none"},
		{"gc.auto", "0"}, // avoid surprise repacks mid-review; prune is a cache concern
	} {
		if _, err := g.run(ctx, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, " ")
}
