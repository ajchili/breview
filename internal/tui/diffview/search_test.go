package diffview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/forge"
)

// typeKeys sends text as individual key presses (spaces included).
func typeKeys(m Model, s string) Model {
	for _, r := range s {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func search(m Model, q string) Model {
	m = press(m, "/")
	m = typeKeys(m, q)
	m, _ = m.Update(key("enter"))
	return m
}

func cursorText(m Model) string { return m.rowText(m.rows[m.cursor]) }

func TestSearchSmartCaseAndWrap(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	m = press(m, "/")
	m = typeKeys(m, "new")
	if !strings.Contains(plain(m), "/new█") {
		t.Errorf("prompt not shown:\n%s", plain(m))
	}
	m, _ = m.Update(key("enter"))
	if cursorText(m) != "\tnew()" {
		t.Fatalf("first match = %q", cursorText(m))
	}
	if !strings.Contains(plain(m), "/new · ") || !strings.Contains(plain(m), "n/N next/prev") {
		t.Errorf("search status missing:\n%s", plain(m))
	}

	// n goes to the next match: inside collapsed README.md, which expands.
	m = press(m, "n")
	if currentPath(m) != "README.md" || cursorText(m) != "new readme" {
		t.Fatalf("n → %s %q", currentPath(m), cursorText(m))
	}
	if m.collapsed[0] {
		t.Error("README.md should expand to show the match")
	}
	// Wraps back to the first match; N goes back.
	m = press(m, "n")
	if cursorText(m) != "\tnew()" || !strings.Contains(plain(m), "search wrapped") {
		t.Errorf("wrap → %q", cursorText(m))
	}
	m = press(m, "N")
	if cursorText(m) != "new readme" {
		t.Errorf("N → %q", cursorText(m))
	}

	// Uppercase makes it case-sensitive.
	m = search(m, "NEW")
	if !strings.Contains(plain(m), "Pattern not found: NEW") {
		t.Error("NEW should not match lowercase text")
	}
}

func TestSearchPromptEditingAndCancel(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	start := m.cursor
	m = press(m, "/")
	m = typeKeys(m, "qx")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.input != "q" {
		t.Errorf("input = %q", m.input)
	}
	// q typed into the prompt must not leave the view.
	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil || m.prompting || m.cursor != start {
		t.Error("esc should just close the prompt")
	}
}

func TestEscClearsSearchThenNJumpsThreads(t *testing.T) {
	threads := []forge.Thread{{ID: "1", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 51, Comments: []forge.Comment{{Author: "a", Body: "hm"}}}}
	m := loadWithThreads(t, sampleFiles(), nil, threads, 140, 60)
	m = search(m, "ctx")
	m, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil || m.query != "" {
		t.Fatal("first esc should clear the search, not go back")
	}
	m = press(m, "n")
	if m.rows[m.cursor].kind != rowThread {
		t.Error("n should jump to a thread once the search is cleared")
	}
	m = press(m, "g", "g", "]", "c")
	if m.rows[m.cursor].kind != rowThread {
		t.Error("]c should jump to a thread")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil {
		t.Error("esc without a search goes back")
	}
}

func TestSearchFindsInSplitAndPaths(t *testing.T) {
	m := load(t, sampleFiles(), nil, 160, 60)
	m = press(m, "t", "s")
	m = search(m, "old()")
	if r := m.rows[m.cursor]; r.kind != rowPair {
		t.Errorf("split match row = %+v", r)
	}
	m = search(m, "main.go")
	if m.rows[m.cursor].kind != rowFile || currentPath(m) != "cmd/main.go" {
		t.Errorf("path match → %s", currentPath(m))
	}
}
