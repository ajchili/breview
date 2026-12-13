package diffview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/diff"
)

func TestWrapBreaks(t *testing.T) {
	cases := []struct {
		text string
		w    int
		want string
	}{
		{"short", 10, "[0]"},
		{"exactly10!", 10, "[0]"},
		{"aaaa bbbb cccc", 10, "[0 10]"}, // after the last space that fits
		{"aaaa bbbb cccc", 7, "[0 5 10]"},
		{"f(a, b, c, d)", 8, "[0 8]"},          // after ", "
		{"abcdefghijklmnop", 5, "[0 5 10 15]"}, // no break spots: hard breaks
		{"", 5, "[0]"},
	}
	for _, c := range cases {
		if got := fmt.Sprint(wrapBreaks(c.text, c.w)); got != c.want {
			t.Errorf("wrapBreaks(%q, %d) = %s, want %s", c.text, c.w, got, c.want)
		}
	}
}

const longLine = "result := computeSomething(alpha, beta, gamma, delta, epsilon, zeta, eta, theta)"

func longFiles() []diff.File {
	return []diff.File{
		file("main.go", diff.Modified, "@@ -1,3 +1,3 @@\n a\n-"+longLine+"\n+"+strings.ToUpper(longLine)+"\n b\n"),
	}
}

func TestWrapUnified(t *testing.T) {
	const w = 60
	m := load(t, longFiles(), nil, w, 30)
	if strings.Contains(plain(m), "theta") {
		t.Fatal("long line should be cut off before wrapping is on")
	}
	m = press(m, "w")
	if !m.Wrap() {
		t.Fatal("w should turn wrapping on")
	}
	out := plain(m)
	for _, want := range []string{"theta)", "THETA)", "computeSomething("} {
		if !strings.Contains(out, want) {
			t.Errorf("wrapped view lacks %q:\n%s", want, out)
		}
	}
	for i, l := range strings.Split(m.View(), "\n") {
		if lw := ansi.StringWidth(l); lw > w {
			t.Errorf("line %d is %d wide", i, lw)
		}
	}
	// j steps over whole lines, never onto a continuation row.
	var texts []string
	for range 6 {
		r := m.rows[m.cursor]
		if r.seg != 0 {
			t.Fatalf("cursor on continuation row %+v", r)
		}
		if r.kind == rowLine {
			texts = append(texts, r.line.Text)
		}
		m = press(m, "j")
	}
	if got := strings.Join(texts, "|"); got != "a|"+longLine+"|"+strings.ToUpper(longLine)+"|b" {
		t.Errorf("lines visited = %q", got)
	}
	// k from "b" lands on the first row of the wrapped line above.
	m = press(m, "k")
	if r := m.rows[m.cursor]; r.seg != 0 || r.line.Text != strings.ToUpper(longLine) {
		t.Errorf("k → %+v", r)
	}
	// The whole cursor line is highlighted, not just its first row.
	cur := 0
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, "\x1b[7m") {
			cur++
		}
	}
	if cur < 2 {
		t.Errorf("cursor highlights %d rows, want every row of the wrapped line", cur)
	}
	// Search matches the wrapped line once.
	m = press(m, "/", "t", "h", "e", "t", "a", "enter")
	if r := m.rows[m.cursor]; r.seg != 0 || !strings.Contains(m.status, "2 matches") {
		t.Errorf("search → row %+v, status %q", r, m.status)
	}
	if n := m.countMatches(smartMatcher("theta")); n != 2 {
		t.Errorf("matches = %d, want 2", n)
	}
	m = press(m, "esc", "w")
	if strings.Contains(plain(m), "theta") {
		t.Error("w again should cut long lines off")
	}
}

func TestWrapSplit(t *testing.T) {
	const w = 120
	m := load(t, longFiles(), nil, w, 30)
	m = press(m, "t", "s", "w")
	out := plain(m)
	both := false
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "theta)") && strings.Contains(l, "THETA)") {
			both = true
		}
	}
	if !both {
		t.Errorf("both sides should wrap onto the same rows:\n%s", out)
	}
	for i, l := range strings.Split(m.View(), "\n") {
		if lw := ansi.StringWidth(l); lw > w {
			t.Errorf("line %d is %d wide", i, lw)
		}
	}
}
