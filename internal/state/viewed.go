// Package state persists per-user review state that isn't stored on the
// forge: which files have been viewed, and draft review comments.
//
// It lives under $XDG_DATA_HOME/breview, not the cache directory: this is
// user work and must survive clearing the cache.
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// DataDir returns $XDG_DATA_HOME/breview, falling back to
// ~/.local/share/breview.
func DataDir() (string, error) {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "breview"), nil
}

// Viewed stores which files of a change the user has marked viewed. Each
// entry records a fingerprint of the file's diff, so a mark stops applying
// once a new push changes that file.
type Viewed struct {
	Dir string
}

// NewViewed returns a store rooted at <data dir>/viewed.
func NewViewed() (*Viewed, error) {
	d, err := DataDir()
	if err != nil {
		return nil, err
	}
	return &Viewed{Dir: filepath.Join(d, "viewed")}, nil
}

func (v *Viewed) path(ref forge.ChangeRef) string { return refPath(v.Dir, ref) }

// refPath is <dir>/<account>/<repo>/<number>.json. Repo paths contain
// slashes (GitLab subgroups); they stay directories, but anything that
// could escape dir is neutralised.
func refPath(dir string, ref forge.ChangeRef) string {
	repo := strings.ReplaceAll(ref.Repo, "..", "_")
	return filepath.Join(dir, safe(ref.Account), filepath.FromSlash(repo), strconv.FormatInt(ref.Number, 10)+".json")
}

func safe(s string) string {
	return strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(s)
}

// Load returns path → fingerprint for the change. Missing or unreadable
// files yield an empty map.
func (v *Viewed) Load(ref forge.ChangeRef) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(v.path(ref))
	if err != nil {
		return out
	}
	_ = json.Unmarshal(data, &out)
	return out
}

// Save writes path → fingerprint for the change, removing the file when
// nothing is marked.
func (v *Viewed) Save(ref forge.ChangeRef, marks map[string]string) error {
	return writeJSON(v.path(ref), marks, len(marks) == 0)
}

// writeJSON atomically writes v to p (0600), or removes p when empty.
func writeJSON(p string, v any, empty bool) error {
	if empty {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Fingerprint identifies a file's current diff content.
func Fingerprint(f diff.File) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%v\x00%v\x00", f.OldPath, f.NewPath, f.Status, f.Binary, f.Unavailable)
	for _, hk := range f.Hunks {
		fmt.Fprintf(h, "@%d,%d,%d,%d\n", hk.OldStart, hk.OldLines, hk.NewStart, hk.NewLines)
		for _, l := range hk.Lines {
			fmt.Fprintf(h, "%d%s\n", l.Kind, l.Text)
		}
	}
	if f.Unavailable || f.Binary {
		fmt.Fprintf(h, "+%d-%d", f.Additions, f.Deletions)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
