package diffview

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// clonerProvider adds forge.Cloner to fakeProvider.
type clonerProvider struct {
	fakeProvider
	srcErr error
}

func (c clonerProvider) CloneSource(context.Context, forge.ChangeRef) (forge.CloneSource, error) {
	return forge.CloneSource{URL: "https://example.com/o/r.git"}, c.srcErr
}

type fakeLocal struct {
	files []diff.File
	err   error
	calls *int
}

func (f fakeLocal) Diff(context.Context, forge.ChangeRef, forge.CloneSource) ([]diff.File, error) {
	*f.calls++
	return f.files, f.err
}

func loadLocal(t *testing.T, p forge.Provider, l LocalDiffer) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref7, Title: "Add thing"},
		Provider: p,
		Collapse: config.DefaultCollapse,
		Width:    140, Height: 60,
		Local: l,
		Now:   func() time.Time { return t0 },
	})
	return run(m, m.Init())
}

func hugeJSON() diff.File {
	return file("huge.json", diff.Modified, "@@ -1 +1 @@\n-{\"old\":1}\n+{\"new\":2}\n")
}

func TestLocalFillsUnavailableFiles(t *testing.T) {
	calls := 0
	m := loadLocal(t, clonerProvider{fakeProvider: fakeProvider{files: sampleFiles()}},
		fakeLocal{files: []diff.File{hugeJSON()}, calls: &calls})
	if calls != 1 {
		t.Fatalf("local diff calls = %d", calls)
	}
	f := m.files[6]
	if f.Unavailable || len(f.Hunks) != 1 {
		t.Fatalf("huge.json not replaced: %+v", f)
	}
	if !strings.Contains(plain(m), `{"new":2}`) || strings.Contains(plain(m), "Diff not provided") {
		t.Errorf("local diff not shown:\n%s", plain(m))
	}
	// Other files keep their API diffs.
	if m.files[1].Path() != "internal/cli/auth.go" || len(m.files[1].Hunks) != 2 {
		t.Error("API files should be untouched")
	}
}

func TestLocalNotUsedWhenAPIDiffComplete(t *testing.T) {
	calls := 0
	files := sampleFiles()[:5] // no unavailable files
	m := loadLocal(t, clonerProvider{fakeProvider: fakeProvider{files: files}}, fakeLocal{calls: &calls})
	if calls != 0 || m.localLoading {
		t.Errorf("calls = %d", calls)
	}
}

func TestLocalReplacesFailedAPIDiff(t *testing.T) {
	calls := 0
	p := clonerProvider{fakeProvider: fakeProvider{err: errors.New("diff too large")}}
	m := loadLocal(t, p, fakeLocal{files: []diff.File{hugeJSON()}, calls: &calls})
	if m.err != nil || len(m.files) != 1 || m.files[0].Path() != "huge.json" {
		t.Fatalf("err=%v files=%+v", m.err, m.files)
	}
}

func TestLocalFailureIsExplained(t *testing.T) {
	calls := 0
	m := loadLocal(t, clonerProvider{fakeProvider: fakeProvider{files: sampleFiles()}},
		fakeLocal{err: errors.New("git fetch: auth failed"), calls: &calls})
	v := plain(m)
	if !strings.Contains(v, "git fallback failed: git fetch: auth failed") {
		t.Errorf("failure not shown on the file:\n%s", v)
	}

	// Both errors when the API failed too.
	p := clonerProvider{fakeProvider: fakeProvider{err: errors.New("diff too large")}, srcErr: errors.New("no repo")}
	m = loadLocal(t, p, fakeLocal{calls: &calls})
	if v := plain(m); !strings.Contains(v, "diff too large") || !strings.Contains(v, "no repo") {
		t.Errorf("combined error missing:\n%s", v)
	}
}

func TestLocalShowsProgress(t *testing.T) {
	m := New(Options{Summary: forge.ChangeSummary{Ref: ref7}, Provider: clonerProvider{fakeProvider: fakeProvider{files: sampleFiles()}},
		Local: fakeLocal{calls: new(int)}, Width: 140, Height: 60, Collapse: config.DefaultCollapse})
	m, cmd := m.Update(loadedMsg{seq: m.seq, files: sampleFiles()})
	if cmd == nil || !m.localLoading || !strings.Contains(plain(m), "fetching it with git") {
		t.Errorf("progress not shown:\n%s", plain(m))
	}
}
