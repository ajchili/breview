package diffview

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
)

// longFile is a file whose diff shows lines 1–40.
func longFile() []diff.File {
	var b strings.Builder
	b.WriteString("@@ -0,0 +1,40 @@\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "+line %d\n", i)
	}
	return []diff.File{file("main.go", diff.Added, b.String())}
}

func pressKeys(m Model, keys ...string) Model {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "enter":
			msg = key("enter")
		default:
			msg = key(k)
		}
		m, _ = m.Update(msg)
	}
	return m
}

func lineAt(t *testing.T, m Model) int {
	t.Helper()
	l, ok := m.rowLineNumber(m.rows[m.cursor])
	if !ok {
		t.Fatalf("cursor on a %v row", m.rows[m.cursor].kind)
	}
	return l
}

func toLine(t *testing.T, m Model, n int) Model {
	t.Helper()
	for i, r := range m.rows {
		if l, ok := m.rowLineNumber(r); ok && l == n {
			m.cursor = i
			return m
		}
	}
	t.Fatalf("no line %d", n)
	return m
}

func TestCountedMoves(t *testing.T) {
	m := toLine(t, load(t, longFile(), nil, 100, 60), 1)

	m = pressKeys(m, "2", "0")
	if !strings.Contains(plain(m), "20  (j/k moves 20 lines") {
		t.Errorf("count not shown:\n%s", plain(m))
	}
	m = pressKeys(m, "j")
	if got := lineAt(t, m); got != 21 {
		t.Errorf("20j: line %d", got)
	}
	if m = pressKeys(m, "5", "k"); lineAt(t, m) != 16 {
		t.Errorf("5k: line %d", lineAt(t, m))
	}
	if m = pressKeys(m, "j"); lineAt(t, m) != 17 {
		t.Error("the count should apply once")
	}
	if m = pressKeys(m, "9", "9", "j"); lineAt(t, m) != 40 {
		t.Errorf("past the end should stop at the last line, got %d", lineAt(t, m))
	}

	// esc cancels a count instead of leaving the diff.
	m, cmd := pressKeys(m, "3").Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil || m.count != 0 {
		t.Errorf("esc: cmd=%v count=%d", cmd != nil, m.count)
	}
}

func TestColonCommands(t *testing.T) {
	m := toLine(t, load(t, longFile(), nil, 100, 60), 1)
	m = pressKeys(m, ":", "2", "0", "j")
	if !strings.Contains(plain(m), ":20j█") {
		t.Errorf("prompt not shown:\n%s", plain(m))
	}
	if m = pressKeys(m, "enter"); lineAt(t, m) != 21 {
		t.Errorf(":20j: line %d", lineAt(t, m))
	}
	if m = pressKeys(m, ":", "5", "k", "enter"); lineAt(t, m) != 16 {
		t.Errorf(":5k: line %d", lineAt(t, m))
	}
	if m = pressKeys(m, ":", "3", "3", "enter"); lineAt(t, m) != 33 {
		t.Errorf(":33: line %d", lineAt(t, m))
	}
	if m = pressKeys(m, ":", "x", "enter"); !strings.Contains(plain(m), "Unknown command :x") {
		t.Errorf("bad command:\n%s", plain(m))
	}
	if m = pressKeys(m, ":", "9", "esc"); m.commanding || lineAt(t, m) != 33 {
		t.Error("esc should cancel the prompt")
	}
}

func TestGotoLineOutsideTheDiff(t *testing.T) {
	m := load(t, sampleFiles(), nil, 100, 60)
	// auth.go shows lines 10–12 and 50–51.
	m = toLine(t, m, 10)
	for m.files[m.rows[m.cursor].file].Path() != "internal/cli/auth.go" {
		m.cursor++
		m = toLine(t, m, 10)
	}
	if m = pressKeys(m, ":", "3", "0", "enter"); lineAt(t, m) != 50 || !strings.Contains(plain(m), "Line 30 isn't in the diff; went to line 50") {
		t.Errorf(":30 went to %d:\n%s", lineAt(t, m), plain(m))
	}
	if m = pressKeys(m, ":", "9", "9", "enter"); lineAt(t, m) != 51 {
		t.Errorf(":99 went to %d", lineAt(t, m))
	}
}
