package diffview

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

type fakeProvider struct {
	files   []diff.File
	err     error
	threads []forge.Thread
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
func (f fakeProvider) ListThreads(context.Context, forge.ChangeRef) ([]forge.Thread, error) {
	return f.threads, nil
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
	return loadWithThreads(t, files, err, nil, w, h)
}

func loadWithThreads(t *testing.T, files []diff.File, err error, threads []forge.Thread, w, h int) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: forge.ChangeRef{Repo: "o/r", Number: 7}, Title: "Add thing"},
		Provider: fakeProvider{files, err, threads},
		Collapse: config.DefaultCollapse,
		Width:    w, Height: h,
		Dark: true,
		Now:  func() time.Time { return t0 },
	})
	batch, ok := m.Init()().(tea.BatchMsg)
	if !ok {
		t.Fatal("Init should batch diff and thread loads")
	}
	for _, c := range batch {
		m, _ = m.Update(c())
	}
	return m
}

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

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
		"0/4 viewed · 3 collapsed", "Collapsed (3)",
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

func sampleThreads() []forge.Thread {
	c := func(who, body string, ago time.Duration) forge.Comment {
		return forge.Comment{Author: who, Body: body, CreatedAt: t0.Add(-ago)}
	}
	return []forge.Thread{
		// On the added line "\tnew()" (new line 11) of auth.go.
		{ID: "1", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11, Comments: []forge.Comment{
			c("bob", "Should this handle errors?", 2*time.Hour), c("alice", "Good catch, fixed.", time.Hour)}},
		// On the removed line "\told()" (old line 11).
		{ID: "2", Path: "internal/cli/auth.go", Side: forge.SideOld, Line: 11, Resolved: true, Comments: []forge.Comment{
			c("carol", "Why remove this?", 48*time.Hour)}},
		// Outdated: line no longer in the diff.
		{ID: "3", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 0, Comments: []forge.Comment{
			c("dave", "Old comment", 72*time.Hour)}},
		// On a collapsed file.
		{ID: "4", Path: "README.md", Side: forge.SideNew, Line: 1, Comments: []forge.Comment{
			c("erin", "Typo here", time.Hour)}},
	}
}

func TestThreadsRenderAtTheirLines(t *testing.T) {
	m := loadWithThreads(t, sampleFiles(), nil, sampleThreads(), 140, 80)
	out := plain(m)
	for _, want := range []string{
		"💬 @bob · 2h ago", "Should this handle errors?", "↳ @alice · 1h ago", "Good catch, fixed.",
		"💬 @carol · 2d ago · resolved · 1 comment · enter to expand", // resolved threads start folded
		"💬 @dave · 3d ago · outdated",
		"▸ README.md  +1 −1  💬 1  [collapsed]", // badge on collapsed file
	} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q", want)
		}
	}
	if strings.Contains(out, "Why remove this?") {
		t.Error("resolved thread body should be folded")
	}
	// Thread 1 follows its line; outdated thread sits right under the header.
	if strings.Index(out, "+    new()") >= strings.Index(out, "💬 @bob") {
		t.Error("thread should render after its line")
	}
	header, dave, hunk := strings.Index(out, "▾ internal/cli/auth.go"), strings.Index(out, "💬 @dave"), strings.Index(out, "@@ -10,3")
	if header >= dave || dave >= hunk {
		t.Error("outdated thread should sit between the file header and the first hunk")
	}
}

func TestThreadNavigationAndToggle(t *testing.T) {
	m := loadWithThreads(t, sampleFiles(), nil, sampleThreads(), 140, 80)
	m = press(m, "n")
	if r := m.rows[m.cursor]; r.kind != rowThread || m.threads[r.thread].ID != "3" {
		t.Fatalf("first n should reach the outdated thread, got %+v", r)
	}
	m = press(m, "n")
	if m.threads[m.rows[m.cursor].thread].ID != "2" {
		t.Errorf("second n at thread %s", m.threads[m.rows[m.cursor].thread].ID)
	}
	m = press(m, "enter")
	if !strings.Contains(plain(m), "Why remove this?") {
		t.Error("enter on a thread should expand it")
	}
	m = press(m, "n")
	if m.threads[m.rows[m.cursor].thread].ID != "1" {
		t.Errorf("third n at thread %s", m.threads[m.rows[m.cursor].thread].ID)
	}
	m = press(m, "N")
	if m.threads[m.rows[m.cursor].thread].ID != "2" {
		t.Errorf("N should go back, at %s", m.threads[m.rows[m.cursor].thread].ID)
	}
	// Remaining thread is in collapsed README.md: n expands it.
	m = press(m, "n", "n")
	r := m.rows[m.cursor]
	if r.kind != rowThread || m.threads[r.thread].ID != "4" || m.collapsed[r.file] {
		t.Errorf("n should expand the collapsed file and land on its thread, got %+v", r)
	}
}

func TestCodeIsHighlighted(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 40)
	raw := m.View()
	// "func" in a Go hunk header isn't highlighted, but code lines are: the
	// added line must carry more than the plain green marker.
	for _, l := range strings.Split(raw, "\n") {
		if strings.Contains(ansi.Strip(l), "+    new()") {
			if strings.Count(l, "\x1b[") < 3 {
				t.Errorf("added Go line not highlighted: %q", l)
			}
			return
		}
	}
	t.Error("added line not found")
}

func TestWrap(t *testing.T) {
	got := wrap("one two three four\n\nfive", 9)
	want := []string{"one two", "three", "four", "", "five"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrap = %q", got)
	}
	if long := wrap("abcdefghijkl", 5); len(long) != 3 || long[0] != "abcde" {
		t.Errorf("hard break = %q", long)
	}
}

func TestLineBackgroundsByProfile(t *testing.T) {
	hex := func(c color.Color) string {
		if c == nil {
			return "none"
		}
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
	}
	cases := []struct {
		profile  colorprofile.Profile
		dark     bool
		add, del string
	}{
		{colorprofile.TrueColor, true, "#1a4428", "#532426"},
		{colorprofile.Unknown, true, "#1a4428", "#532426"},
		{colorprofile.TrueColor, false, "#d1f8d9", "#ffd7d5"},
		{colorprofile.ANSI256, true, "#005f00", "#5f0000"},
		{colorprofile.ANSI256, false, "#d7ffd7", "#ffd7d7"},
		{colorprofile.ANSI, true, "none", "none"},
	}
	for _, c := range cases {
		m := New(Options{Dark: c.dark, Profile: c.profile})
		if got := hex(m.lineBG(diff.Add)); got != c.add {
			t.Errorf("%v dark=%v add = %s, want %s", c.profile, c.dark, got, c.add)
		}
		if got := hex(m.lineBG(diff.Del)); got != c.del {
			t.Errorf("%v dark=%v del = %s, want %s", c.profile, c.dark, got, c.del)
		}
		if m.lineBG(diff.Context) != nil {
			t.Error("context lines should have no background")
		}
	}
}

func TestHelpOverlay(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	if !strings.Contains(plain(m), "? help") {
		t.Error("footer should point to ?")
	}
	m = press(m, "?")
	v := plain(m)
	for _, want := range []string{"Keys", "Review", "suggest a change", "resolve / unresolve", "ctrl+e"} {
		if !strings.Contains(v, want) {
			t.Errorf("help missing %q", want)
		}
	}
	cur := m.cursor
	m = press(m, "j") // closes without moving
	if m.help || m.cursor != cur {
		t.Error("any key should just close help")
	}
}

func TestShebangScriptIsHighlighted(t *testing.T) {
	line := func(first string) string {
		files := []diff.File{file("bin/deploy", diff.Added, "@@ -0,0 +1,2 @@\n+"+first+"\n+echo \"deploying $1\"\n")}
		m := load(t, files, nil, 140, 40)
		for _, l := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(l), `echo "deploying`) {
				return l
			}
		}
		t.Fatal("script line not found")
		return ""
	}
	plainText, script := line("no shebang here"), line("#!/usr/bin/env bash")
	if strings.Count(script, "\x1b[") <= strings.Count(plainText, "\x1b[") {
		t.Errorf("shebang script not highlighted:\n%q\nvs plain\n%q", script, plainText)
	}
}

func TestFileJumpsTopAlignHeader(t *testing.T) {
	long := func(path string) diff.File {
		var b strings.Builder
		b.WriteString("@@ -0,0 +1,30 @@\n")
		for i := range 30 {
			fmt.Fprintf(&b, "+line %d\n", i)
		}
		return file(path, diff.Added, b.String())
	}
	m := load(t, []diff.File{long("a.go"), long("b.go"), long("c.go"), file("d.go", diff.Added, "@@ -0,0 +1 @@\n+x\n")}, nil, 120, 20)
	top := func(want string) {
		t.Helper()
		r := m.rows[m.cursor]
		if r.kind != rowFile || m.files[r.file].Path() != want || m.offset != m.cursor {
			t.Errorf("want %s's header at the top: cursor %d (%v %s), offset %d", want, m.cursor, r.kind, m.files[r.file].Path(), m.offset)
		}
	}
	m = press(m, "]", "f")
	top("b.go")
	m = press(m, "]", "f")
	top("c.go")
	m = press(m, "j", "j", "[", "f") // inside c.go: back to b.go
	top("b.go")
	m = press(m, "]", "f", "]", "f") // d.go is short: the diff's end limits scrolling
	if r := m.rows[m.cursor]; m.files[r.file].Path() != "d.go" || m.offset != max(0, len(m.rows)-m.bodyRows()) {
		t.Errorf("last file: cursor %d offset %d rows %d", m.cursor, m.offset, len(m.rows))
	}
}

func TestChrome(t *testing.T) {
	m := load(t, sampleFiles(), nil, 120, 30)
	out := plain(m)
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], " breview ") || !strings.Contains(lines[0], "▯▯▯▯ 0/4 viewed") {
		t.Errorf("title bar = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "────") || !strings.HasPrefix(lines[len(lines)-2], "────") {
		t.Errorf("want rules under the title and over the footer:\n%s", out)
	}
	// File headers (other than the cursor's) are shaded bands to the pane's edge.
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(ansi.Strip(l), "▾ cmd/main.go") && !strings.Contains(l, "48;5;236") { // dark theme in tests
			t.Errorf("file header not shaded: %q", l)
		}
		if w := ansi.StringWidth(l); w > 120 {
			t.Errorf("line %d wide: %q", w, ansi.Strip(l))
		}
	}
}

func TestProgressBar(t *testing.T) {
	for _, c := range []struct {
		v, n int
		want string
	}{{0, 4, "▯▯▯▯"}, {2, 4, "▮▮▯▯"}, {1, 40, "▮▯▯▯▯▯▯▯▯▯"}, {40, 40, "▮▮▮▮▮▮▮▮▮▮"}, {0, 0, ""}} {
		if got := ansi.Strip(progressBar(c.v, c.n)); got != c.want {
			t.Errorf("%d/%d = %q, want %q", c.v, c.n, got, c.want)
		}
	}
}
