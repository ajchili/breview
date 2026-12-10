package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheClean(t *testing.T) {
	cache, data := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("XDG_DATA_HOME", data)
	write := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Repeat("x", 2048)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inboxFile := filepath.Join(cache, "breview", "inbox.json")
	clone := filepath.Join(cache, "breview", "repos", "gh", "o", "r.git", "HEAD")
	draft := filepath.Join(data, "breview", "drafts", "gh", "o", "r", "7.json")
	write(inboxFile)
	write(clone)
	write(draft)

	h := newHarness(t)
	out, _, err := h.run("cache", "clean", "--repos")
	if err != nil || !strings.Contains(out, "repos") || !strings.Contains(out, "2.0 KiB") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, err := os.Stat(clone); !os.IsNotExist(err) {
		t.Error("clone should be gone")
	}
	if _, err := os.Stat(inboxFile); err != nil {
		t.Error("--repos should keep the inbox cache")
	}

	out, _, err = h.run("cache", "clean")
	if err != nil || !strings.Contains(out, "Removed") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, err := os.Stat(inboxFile); !os.IsNotExist(err) {
		t.Error("inbox cache should be gone")
	}
	if _, err := os.Stat(draft); err != nil {
		t.Error("drafts must never be cleaned")
	}
	out, _, _ = h.run("cache", "clean")
	if !strings.Contains(out, "Nothing to clean") {
		t.Errorf("second clean: %q", out)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
