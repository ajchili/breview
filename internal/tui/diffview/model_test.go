package diffview

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

type fakeProvider struct {
	files []diff.File
	err   error
}

func (fakeProvider) Account() config.Account { return config.Account{Name: "work"} }
func (fakeProvider) ListReviewRequested(context.Context) ([]forge.ChangeSummary, error) {
	return nil, nil
}
func (fakeProvider) GetChange(context.Context, forge.ChangeRef) (*forge.Change, error) {
	return nil, nil
}
func (fakeProvider) GetChecks(context.Context, forge.ChangeRef, string) ([]forge.Check, error) {
	return nil, nil
}
func (f fakeProvider) GetDiff(context.Context, forge.ChangeRef) ([]diff.File, error) {
	return f.files, f.err
}

func file(path string, status diff.Status, patch string) diff.File {
	f := diff.File{OldPath: path, NewPath: path, Status: status}
	f.Hunks, _ = diff.ParseHunks(patch)
	f.CountLines()
	return f
}

func sampleFiles() []diff.File {
	return []diff.File{
		file("README.md", diff.Modified, "@@ -1 +1 @@\n-old readme\n+new readme\n"),
		file("internal/cli/auth.go", diff.Modified, "@@ -10,3 +10,3 @@ func add() {\n ctx\n-\told()\n+\tnew()\n@@ -50 +50,2 @@\n x\n+y\n"),
		file("internal/cli/auth_test.go", diff.Added, "@@ -0,0 +1 @@\n+package cli\n"),
		file("go.sum", diff.Modified, "@@ -1 +1 @@\n-a\n+b\n"),
		file("cmd/main.go", diff.Deleted, "@@ -1 +0,0 @@\n-package main\n"),
		{OldPath: "logo.png", NewPath: "logo.png", Status: diff.Modified, Binary: true},
		{OldPath: "huge.json", NewPath: "huge.json", Status: diff.Modified, Unavailable: true, Additions: 9000},
	}
}

func key(k string) tea.KeyPressMsg {
	if k == "enter" {
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	return tea.KeyPressMsg{Code: rune(k[0]), Text: k}
}

func load(t *testing.T, files []diff.File, err error, w, h int) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: forge.ChangeRef{Repo: "o/r", Number: 7}, Title: "Add thing"},
		Provider: fakeProvider{files, err},
		Collapse: config.DefaultCollapse,
		Width:    w, Height: h,
	})
	m, _ = m.Update(m.Init()())
	return m
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		m, _ = m.Update(key(k))
	}
	return m
}

func plain(m Model) string { return ansi.Strip(m.View()) }

func currentPath(m Model) string { return m.files[m.currentFile()].Path() }

func TestCollapseGroupOrderAndDefaults(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	var paths []string
	for _, fi := range m.order {
		paths = append(paths, m.files[fi].Path())
	}
	want := "internal/cli/auth.go cmd/main.go logo.png huge.json README.md internal/cli/auth_test.go go.sum"
	if got := strings.Join(paths, " "); got != want {
		t.Errorf("order = %s", got)
	}
	out := plain(m)
	for _, s := range []string{
		"7 files · 3 collapsed", "Collapsed (3)",
		"▸ README.md  +1 −1  [collapsed]", "▸ go.sum",
		"▾ internal/cli/auth.go  +2 −1", "@@ -10,3 +10,3 @@ func add() {",
		"+    new()", "-    old()", // tabs expanded
		"Binary file not shown", "Diff not provided by the forge",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("view missing %q", s)
		}
	}
	if strings.Contains(out, "new readme") {
		t.Error("collapsed file content should be hidden")
	}
}

func TestFileAndHunkNavigationSkipsCollapsed(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	if currentPath(m) != "internal/cli/auth.go" {
		t.Fatalf("start at %s", currentPath(m))
	}
	m = press(m, "]", "h")
	if m.rows[m.cursor].kind != rowHunk {
		t.Error("]h should land on a hunk header")
	}
	m = press(m, "]", "h")
	if m.rows[m.cursor].hunk != 1 {
		t.Error("second ]h should reach the second hunk")
	}
	m = press(m, "]", "f", "]", "f", "]", "f")
	if currentPath(m) != "huge.json" {
		t.Errorf("]f x3 at %s", currentPath(m))
	}
	m = press(m, "]", "f") // only collapsed files remain: stay put
	if currentPath(m) != "huge.json" {
		t.Errorf("]f should skip collapsed files, at %s", currentPath(m))
	}
	m = press(m, "[", "f")
	if currentPath(m) != "logo.png" {
		t.Errorf("[f at %s", currentPath(m))
	}
}

func TestExpandCollapsedFiles(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	m = press(m, "g", "c")
	if currentPath(m) != "README.md" {
		t.Fatalf("gc at %s", currentPath(m))
	}
	m = press(m, "enter")
	if m.collapsed[m.currentFile()] || !strings.Contains(plain(m), "+new readme") {
		t.Error("enter should expand the collapsed file")
	}
	// Once expanded, ]f stops at it.
	m = press(m, "g", "g", "]", "f", "]", "f", "]", "f", "]", "f")
	if currentPath(m) != "README.md" {
		t.Errorf("]f should stop at expanded group file, at %s", currentPath(m))
	}
	m = press(m, "z", "a")
	if !m.collapsed[m.currentFile()] {
		t.Error("za should collapse again")
	}

	m = press(m, "z", "A")
	if _, c := m.groupCount(); c != 0 {
		t.Errorf("zA should expand all, %d still collapsed", c)
	}
	m = press(m, "z", "A")
	if total, c := m.groupCount(); c != total {
		t.Error("second zA should collapse all group files")
	}
}

func TestTreeHighlightsCurrentFileAndHidesWhenNarrow(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 30)
	if !strings.Contains(plain(m), "│") {
		t.Error("wide terminals should show the file tree")
	}
	m = press(m, "t")
	if strings.Contains(plain(m), "│") {
		t.Error("t should hide the tree")
	}
	narrow := load(t, sampleFiles(), nil, 70, 30)
	if strings.Contains(plain(narrow), "│") {
		t.Error("narrow terminals should hide the tree")
	}
}

func TestViewFitsTerminal(t *testing.T) {
	m := load(t, sampleFiles(), nil, 100, 15)
	m = press(m, "G")
	v := m.View()
	if lines := strings.Count(v, "\n") + 1; lines != 15 {
		t.Errorf("view has %d lines, want 15", lines)
	}
	for i, l := range strings.Split(v, "\n") {
		if w := ansi.StringWidth(l); w > 100 {
			t.Errorf("line %d is %d wide", i, w)
		}
	}
}

func TestErrorsAndEmpty(t *testing.T) {
	m := load(t, nil, errors.New("HTTP 500"), 100, 20)
	if !strings.Contains(plain(m), "Could not load diff: HTTP 500") {
		t.Error(plain(m))
	}
	m = load(t, nil, nil, 100, 20)
	if !strings.Contains(plain(m), "No file changes") {
		t.Error(plain(m))
	}
	_, cmd := m.Update(key("q"))
	if _, ok := cmd().(BackMsg); !ok {
		t.Error("q should go back")
	}
}
