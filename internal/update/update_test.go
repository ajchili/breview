package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, tc := range []struct {
		cur, latest string
		want        bool
	}{
		{"v1.3.0", "v1.4.0", true},
		{"v1.3.0", "v1.3.1", true},
		{"v1.9.0", "v1.10.0", true},
		{"v1.3.0", "v2.0.0", true},
		{"v1.3.0", "v1.3.0", false},
		{"v1.4.0", "v1.3.9", false},
		{"dev", "v9.0.0", false},
		{"v1.3.0", "", false},
	} {
		if got := Newer(tc.cur, tc.latest); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v", tc.cur, tc.latest, got)
		}
	}
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipped(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

// fakeGitHub serves releases/latest for version with one archive.
type fakeGitHub struct {
	version  string
	archive  []byte
	name     string
	badSum   bool
	requests int
}

func (f *fakeGitHub) start(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		switch r.URL.Path {
		case "/repos/" + Repo + "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"html_url":"https://example/rel","assets":[
				{"name":%q,"browser_download_url":"%s/dl/archive"},
				{"name":"checksums.txt","browser_download_url":"%s/dl/sums"}]}`, f.version, f.name, srv.URL, srv.URL)
		case "/dl/archive":
			w.Write(f.archive)
		case "/dl/sums":
			sum := sha256.Sum256(f.archive)
			if f.badSum {
				sum[0]++
			}
			fmt.Fprintf(w, "%s  other.tar.gz\n%s  %s\n", strings.Repeat("0", 64), hex.EncodeToString(sum[:]), f.name)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func installed(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "breview")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestInstallTarGz(t *testing.T) {
	f := &fakeGitHub{
		version: "v1.4.0",
		name:    "breview_1.4.0_linux_amd64.tar.gz",
		archive: tarGz(t, map[string]string{"README.md": "hi", "breview": "new binary"}),
	}
	srv := f.start(t)
	c := Client{HTTP: srv.Client(), APIURL: srv.URL, GOOS: "linux", GOARCH: "amd64"}
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	exe := installed(t)
	if err := c.Install(context.Background(), rel, exe); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new binary" {
		t.Errorf("exe = %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(exe); fi.Mode().Perm()&0o100 == 0 {
			t.Errorf("not executable: %v", fi.Mode())
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 && runtime.GOOS != "windows" {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestInstallZip(t *testing.T) {
	f := &fakeGitHub{
		version: "v1.4.0",
		name:    "breview_1.4.0_windows_arm64.zip",
		archive: zipped(t, map[string]string{"breview.exe": "new exe"}),
	}
	srv := f.start(t)
	c := Client{HTTP: srv.Client(), APIURL: srv.URL, GOOS: "windows", GOARCH: "arm64"}
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	exe := installed(t)
	if err := c.Install(context.Background(), rel, exe); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new exe" {
		t.Errorf("exe = %q", got)
	}
}

func TestInstallRejectsBadChecksumAndMissingPlatform(t *testing.T) {
	f := &fakeGitHub{
		version: "v1.4.0",
		name:    "breview_1.4.0_linux_amd64.tar.gz",
		archive: tarGz(t, map[string]string{"breview": "evil"}),
		badSum:  true,
	}
	srv := f.start(t)
	c := Client{HTTP: srv.Client(), APIURL: srv.URL, GOOS: "linux", GOARCH: "amd64"}
	rel, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	exe := installed(t)
	if err := c.Install(context.Background(), rel, exe); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "old" {
		t.Errorf("exe replaced despite bad checksum: %q", got)
	}

	c.GOOS = "plan9"
	if err := c.Install(context.Background(), rel, exe); err == nil || !strings.Contains(err.Error(), "no build for this platform") {
		t.Errorf("err = %v", err)
	}
}

func TestBackground(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	newServer := func() (*fakeGitHub, Client) {
		f := &fakeGitHub{
			version: "v1.4.0",
			name:    "breview_1.4.0_linux_amd64.tar.gz",
			archive: tarGz(t, map[string]string{"breview": "new binary"}),
		}
		srv := f.start(t)
		return f, Client{HTTP: srv.Client(), APIURL: srv.URL, GOOS: "linux", GOARCH: "amd64"}
	}
	ctx := context.Background()

	t.Run("auto installs and remembers the check", func(t *testing.T) {
		f, c := newServer()
		exe, state := installed(t), filepath.Join(t.TempDir(), "update.json")
		got := c.Background(ctx, ModeAuto, "v1.3.0", exe, state, now)
		if !strings.Contains(got, "Updated breview v1.3.0 → v1.4.0") {
			t.Errorf("notice = %q", got)
		}
		if b, _ := os.ReadFile(exe); string(b) != "new binary" {
			t.Errorf("exe = %q", b)
		}
		// Now on v1.4.0: within a day, GitHub isn't asked again.
		f.requests = 0
		if got := c.Background(ctx, ModeAuto, "v1.4.0", exe, state, now.Add(time.Hour)); got != "" || f.requests != 0 {
			t.Errorf("second check: notice %q, %d requests", got, f.requests)
		}
		if got := c.Background(ctx, ModeAuto, "v1.4.0", exe, state, now.Add(25*time.Hour)); got != "" || f.requests == 0 {
			t.Errorf("next day: notice %q, %d requests", got, f.requests)
		}
	})

	t.Run("notify leaves the binary alone", func(t *testing.T) {
		_, c := newServer()
		exe, state := installed(t), filepath.Join(t.TempDir(), "update.json")
		got := c.Background(ctx, ModeNotify, "v1.3.0", exe, state, now)
		if !strings.Contains(got, "v1.4.0 is available") || !strings.Contains(got, "breview update") {
			t.Errorf("notice = %q", got)
		}
		if b, _ := os.ReadFile(exe); string(b) != "old" {
			t.Errorf("exe = %q", b)
		}
	})

	t.Run("off and dev builds do nothing", func(t *testing.T) {
		f, c := newServer()
		exe, state := installed(t), filepath.Join(t.TempDir(), "update.json")
		if got := c.Background(ctx, ModeOff, "v1.3.0", exe, state, now); got != "" {
			t.Errorf("off: %q", got)
		}
		if got := c.Background(ctx, ModeAuto, "dev", exe, state, now); got != "" {
			t.Errorf("dev: %q", got)
		}
		if f.requests != 0 {
			t.Errorf("%d requests", f.requests)
		}
	})
}
