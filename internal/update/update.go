// Package update replaces the running breview binary with the latest GitHub
// release. Downloads are checked against the release's checksums.txt.
package update

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo is where releases are published.
const Repo = "ajchili/breview"

// maxArchive caps a downloaded archive (releases are ~10 MB).
const maxArchive = 200 << 20

// Release is a published GitHub release.
type Release struct {
	Version string  `json:"tag_name"` // "v1.2.3"
	URL     string  `json:"html_url"`
	Assets  []Asset `json:"assets"`
}

// Asset is one file attached to a release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// Client fetches and installs releases.
type Client struct {
	HTTP *http.Client
	// APIURL is the GitHub API base; empty means https://api.github.com.
	APIURL string
	// GOOS and GOARCH select the archive; empty means the running platform.
	GOOS, GOARCH string
}

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// Latest returns the newest published (non-prerelease) release.
func (c Client) Latest(ctx context.Context) (*Release, error) {
	api := c.APIURL
	if api == "" {
		api = "https://api.github.com"
	}
	body, err := c.get(ctx, api+"/repos/"+Repo+"/releases/latest", 1<<20)
	if err != nil {
		return nil, fmt.Errorf("check for updates: %w", err)
	}
	var r Release
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("check for updates: %w", err)
	}
	if _, ok := parse(r.Version); !ok {
		return nil, fmt.Errorf("check for updates: unexpected release tag %q", r.Version)
	}
	return &r, nil
}

func (c Client) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "breview-updater")
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", url, limit)
	}
	return body, nil
}

// Newer reports whether latest is a higher version than current. A current
// version that isn't a release ("dev") is never older.
func Newer(current, latest string) bool {
	c, ok1 := parse(current)
	l, ok2 := parse(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := range c {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// parse reads "v1.2.3" (a "-suffix" is ignored).
func parse(v string) ([3]int, bool) {
	var out [3]int
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// archiveName is goreleaser's name for this platform's archive.
func (c Client) archiveName(version string) string {
	goos, goarch := c.GOOS, c.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("breview_%s_%s_%s%s", strings.TrimPrefix(version, "v"), goos, goarch, ext)
}

func (c Client) binaryName() string {
	if c.GOOS == "windows" || (c.GOOS == "" && runtime.GOOS == "windows") {
		return "breview.exe"
	}
	return "breview"
}

// Install downloads rel for this platform, verifies its checksum and
// replaces the executable at exe with it.
func (c Client) Install(ctx context.Context, rel *Release, exe string) error {
	name := c.archiveName(rel.Version)
	var archiveURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case name:
			archiveURL = a.URL
		case "checksums.txt":
			sumsURL = a.URL
		}
	}
	if archiveURL == "" {
		return fmt.Errorf("release %s has no build for this platform (%s)", rel.Version, name)
	}
	if sumsURL == "" {
		return fmt.Errorf("release %s has no checksums.txt", rel.Version)
	}

	sums, err := c.get(ctx, sumsURL, 1<<20)
	if err != nil {
		return fmt.Errorf("download checksums: %w", err)
	}
	want, err := checksumFor(sums, name)
	if err != nil {
		return err
	}
	archive, err := c.get(ctx, archiveURL, maxArchive)
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	got := sha256.Sum256(archive)
	if hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s failed its checksum; not installing it", name)
	}

	var bin []byte
	if strings.HasSuffix(name, ".zip") {
		bin, err = fromZip(archive, c.binaryName())
	} else {
		bin, err = fromTarGz(archive, c.binaryName())
	}
	if err != nil {
		return fmt.Errorf("unpack %s: %w", name, err)
	}
	return replace(exe, bin)
}

// checksumFor finds name's SHA-256 in a checksums.txt ("<hex>  <name>").
func checksumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && f[1] == name {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

func fromTarGz(archive []byte, bin string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("no %s in archive", bin)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && path.Base(h.Name) == bin {
			return io.ReadAll(io.LimitReader(tr, maxArchive))
		}
	}
}

func fromZip(archive []byte, bin string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.Mode().IsRegular() && path.Base(f.Name) == bin {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxArchive))
		}
	}
	return nil, fmt.Errorf("no %s in archive", bin)
}

// replace swaps exe for bin. The new file is written next to exe and
// renamed over it, so exe is never half-written. Windows can't replace a
// running executable but can rename it, so the old one is moved aside to
// exe.old (removed by the next update, or by CleanupOld).
func replace(exe string, bin []byte) error {
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".breview-update-*")
	if err != nil {
		return writableErr(dir, err)
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	_, werr := tmp.Write(bin)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return writableErr(dir, err)
		}
		if err := os.Rename(tmp.Name(), exe); err != nil {
			_ = os.Rename(old, exe) // put the old one back
			return writableErr(dir, err)
		}
		return nil
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return writableErr(dir, err)
	}
	return nil
}

func writableErr(dir string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("can't replace breview in %s (permission denied); rerun with permission to write there, or reinstall it somewhere you own: %w", dir, err)
	}
	return fmt.Errorf("install update: %w", err)
}

// CleanupOld removes the exe.old a Windows update leaves behind.
func CleanupOld(exe string) { _ = os.Remove(exe + ".old") }

// Executable returns the path of the running binary, symlinks resolved.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// CheckInterval is how often the TUI looks for a new release.
const CheckInterval = 24 * time.Hour

// State remembers the last check so the TUI doesn't ask GitHub every launch.
type State struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

// LoadState reads path; a missing or broken file is an empty state.
func LoadState(path string) State {
	var s State
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	return s
}

// SaveState writes path, creating its directory.
func SaveState(path string, s State) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// Update modes (config "updates").
const (
	ModeAuto   = "auto"   // install new releases in the background (default)
	ModeNotify = "notify" // only say a new release is out
	ModeOff    = "off"
)

// Background is the TUI's update check. At most once per CheckInterval it
// asks GitHub for the latest release (remembered in statePath); if that is
// newer than current it installs it over exe (ModeAuto) or just reports it
// (ModeNotify). It returns a one-line notice for the user, or "" when
// there's nothing to say. Failing to check is silent: it's not worth
// bothering anyone over.
func (c Client) Background(ctx context.Context, mode, current, exe, statePath string, now time.Time) string {
	if mode == ModeOff {
		return ""
	}
	if _, ok := parse(current); !ok {
		return "" // dev builds don't update themselves
	}
	st := LoadState(statePath)
	var rel *Release
	if now.Sub(st.CheckedAt) >= CheckInterval || Newer(current, st.Latest) {
		r, err := c.Latest(ctx)
		if err != nil {
			return ""
		}
		rel = r
		_ = SaveState(statePath, State{CheckedAt: now, Latest: r.Version})
	}
	if rel == nil || !Newer(current, rel.Version) {
		return ""
	}
	if mode == ModeNotify {
		return fmt.Sprintf("breview %s is available (you have %s): run `breview update`", rel.Version, current)
	}
	CleanupOld(exe)
	if err := c.Install(ctx, rel, exe); err != nil {
		return fmt.Sprintf("breview %s is available, but updating failed (%v): run `breview update`", rel.Version, err)
	}
	return fmt.Sprintf("Updated breview %s → %s; restart to use it", current, rel.Version)
}

// DefaultStatePath returns $XDG_CACHE_HOME/breview/update.json, falling back
// to ~/.cache/breview/update.json.
func DefaultStatePath() (string, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "breview", "update.json"), nil
}
