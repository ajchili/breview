package diffview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

func TestPairLines(t *testing.T) {
	hs, err := diff.ParseHunks("@@ -1,6 +1,5 @@\n a\n-b\n-c\n-d\n+B\n+C\n e\n+f\n-g\n")
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(pairLines(hs[0].Lines))
	// a|a, b|B, c|C, d|-, e|e, -|f (add before del), g|-
	want := "[[0 0] [1 4] [2 5] [3 -1] [6 6] [-1 7] [8 -1]]"
	if got != want {
		t.Errorf("pairs = %s, want %s", got, want)
	}
}

func TestSplitLayout(t *testing.T) {
	m := load(t, sampleFiles(), nil, 160, 40)
	// Cursor on the "+\tnew()" line of auth.go.
	for m.rows[m.cursor].kind != rowLine || m.rows[m.cursor].line.Text != "\tnew()" {
		m = press(m, "j")
	}
	m = press(m, "s")
	r := m.rows[m.cursor]
	if r.kind != rowPair {
		t.Fatalf("cursor row kind = %v after s", r.kind)
	}
	f := m.files[r.file]
	if f.Hunks[r.hunk].Lines[r.li].Text != "\told()" || f.Hunks[r.hunk].Lines[r.li2].Text != "\tnew()" {
		t.Errorf("cursor pair = %+v; want old() | new()", r)
	}
	// Old and new versions share one screen row.
	var both bool
	for _, l := range strings.Split(plain(m), "\n") {
		if strings.Contains(l, "old()") && strings.Contains(l, "new()") {
			both = true
		}
	}
	if !both {
		t.Errorf("old and new not side by side:\n%s", plain(m))
	}
	if h := press(m, "?"); !strings.Contains(plain(h), "unified / side-by-side") {
		t.Error("help should mention s")
	}
	// Every rendered row fits the width.
	for i, l := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(l); w > 160 {
			t.Errorf("line %d is %d wide", i, w)
		}
	}
	// Back to unified, cursor still on the same line.
	m = press(m, "s")
	if r := m.rows[m.cursor]; r.kind != rowLine || (r.line.Text != "\told()" && r.line.Text != "\tnew()") {
		t.Errorf("after unsplit cursor = %+v", r)
	}
	if m.Split() {
		t.Error("Split() should be false after toggling back")
	}
}

func TestSplitNeedsWidth(t *testing.T) {
	m := load(t, sampleFiles(), nil, 120, 40) // tree takes 40 → diff pane 79
	m = press(m, "s")
	if m.split {
		t.Fatal("split should refuse a narrow pane")
	}
	if !strings.Contains(plain(m), "Side-by-side needs") {
		t.Error("explain why split was refused")
	}
	m = press(m, "t", "s") // hiding the tree makes room
	if !m.splitActive() {
		t.Fatal("split should work with the tree hidden")
	}
	m = press(m, "t") // tree back: chosen, but rendered unified until there is room
	if m.splitActive() || !m.split {
		t.Errorf("split=%v active=%v", m.split, m.splitActive())
	}
	for _, r := range m.rows {
		if r.kind == rowPair {
			t.Fatal("narrow pane should render unified rows")
		}
	}
}

func TestSplitThreadsFollowPairs(t *testing.T) {
	threads := []forge.Thread{
		{ID: "1", Path: "internal/cli/auth.go", Side: forge.SideOld, Line: 11, Comments: []forge.Comment{{Author: "a", Body: "why remove"}}},
		{ID: "2", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11, Comments: []forge.Comment{{Author: "b", Body: "nice"}}},
	}
	m := loadWithThreads(t, sampleFiles(), nil, threads, 160, 60)
	m = press(m, "s")
	var seen []string
	for i, r := range m.rows {
		if r.kind == rowThread && strings.HasPrefix(r.text, "💬") {
			j := i - 1
			for j > 0 && m.rows[j].kind == rowThread {
				j--
			}
			prev := m.rows[j]
			seen = append(seen, r.text)
			if prev.kind != rowPair || prev.li2 < 0 || m.files[prev.file].Hunks[prev.hunk].Lines[prev.li2].Text != "\tnew()" {
				t.Errorf("thread %q placed after %+v", r.text, prev)
			}
		}
	}
	if len(seen) != 2 {
		t.Errorf("threads shown = %v", seen)
	}
}
