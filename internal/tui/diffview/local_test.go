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
	"github.com/ajchili/breview/internal/localdiff"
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
	// full answers whole-file requests.
	full     []diff.File
	lastOpts *localdiff.Options
}

func (f fakeLocal) Diff(_ context.Context, _ forge.ChangeRef, _ forge.CloneSource, o localdiff.Options) ([]diff.File, error) {
	if f.lastOpts != nil {
		*f.lastOpts = o
	}
	if o.Context == localdiff.FullFile {
		return f.full, f.err
	}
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

func TestLocalAddsFilesBeyondTheForgeLimit(t *testing.T) {
	calls := 0
	listed := sampleFiles()[:5] // nothing unavailable
	extra := file("zz/extra.go", diff.Added, "@@ -0,0 +1 @@\n+package zz\n")
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref7},
		Change:   &forge.Change{ChangedFiles: 6},
		Provider: clonerProvider{fakeProvider: fakeProvider{files: listed}},
		Local:    fakeLocal{files: append(sampleFiles()[:5], extra), calls: &calls},
		Collapse: config.DefaultCollapse, Width: 140, Height: 60,
	})
	m = run(m, m.Init())
	if calls != 1 || len(m.files) != 6 || m.files[5].Path() != "zz/extra.go" {
		t.Fatalf("calls=%d files=%d", calls, len(m.files))
	}
	if !strings.Contains(plain(m), "Added 1 file(s) the forge didn't list") || !strings.Contains(plain(m), "zz/extra.go") {
		t.Errorf("view:\n%s", plain(m))
	}

	// A complete list doesn't trigger git.
	calls = 0
	m = New(Options{
		Summary: forge.ChangeSummary{Ref: ref7}, Change: &forge.Change{ChangedFiles: 5},
		Provider: clonerProvider{fakeProvider: fakeProvider{files: listed}}, Local: fakeLocal{calls: &calls},
		Width: 140, Height: 60,
	})
	_ = run(m, m.Init())
	if calls != 0 {
		t.Error("git should not run when the list is complete")
	}
}

func TestFullFileToggle(t *testing.T) {
	calls := 0
	var opts localdiff.Options
	full := file("internal/cli/auth.go", diff.Modified, "@@ -9,4 +9,4 @@\n top\n ctx\n-\told()\n+\tnew()\n the end\n")
	m := loadLocal(t, clonerProvider{fakeProvider: fakeProvider{files: sampleFiles()[:5]}},
		fakeLocal{calls: &calls, full: []diff.File{full}, lastOpts: &opts})
	if calls != 0 {
		t.Fatalf("no fallback needed, but local diff ran %d times", calls)
	}
	onAdded := func(m Model) bool {
		r := m.rows[m.cursor]
		return r.kind == rowLine && r.file == 1 && m.files[1].Hunks[r.hunk].Lines[r.li].Text == "\tnew()"
	}
	for i := range m.rows {
		m.cursor = i
		if onAdded(m) {
			break
		}
	}
	if !onAdded(m) {
		t.Fatal("no row for the added line")
	}

	next, cmd := m.Update(key("E"))
	m = run(next, cmd)
	if !strings.Contains(plain(m), "the end") || !strings.Contains(plain(m), "[full file]") {
		t.Fatalf("whole file not shown:\n%s", plain(m))
	}
	if opts.Context != localdiff.FullFile || len(opts.Paths) != 1 || opts.Paths[0] != "internal/cli/auth.go" {
		t.Errorf("opts = %+v", opts)
	}
	if !onAdded(m) {
		t.Error("cursor left the line it was on")
	}

	m = press(m, "E")
	if strings.Contains(plain(m), "the end") || strings.Contains(plain(m), "[full file]") {
		t.Errorf("E again should go back to the patch:\n%s", plain(m))
	}
	if !onAdded(m) {
		t.Error("cursor left the line it was on after going back")
	}
}

func TestFullFileNeedsGit(t *testing.T) {
	m := load(t, sampleFiles()[:5], nil, 140, 60)
	m = press(m, "E")
	if !strings.Contains(m.status, "needs git") {
		t.Errorf("status = %q", m.status)
	}
}
