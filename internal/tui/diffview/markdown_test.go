package diffview

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownLines(t *testing.T) {
	m := Model{mdCache: map[mdKey][]string{}}
	src := "## Summary\n\nThis **adds** a `cache`:\n\n- one\n- two\n\n```go\nx := 1\n```"
	lines := m.markdownLines(src, 40)
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = ansi.Strip(l)
		if w := ansi.StringWidth(l); w > 40 {
			t.Errorf("line %d is %d cells wide: %q", i, w, plain[i])
		}
	}
	got := strings.Join(plain, "\n")
	for _, raw := range []string{"**adds**", "`cache`", "```", "- one"} {
		if strings.Contains(got, raw) {
			t.Errorf("raw markdown %q left in output:\n%s", raw, got)
		}
	}
	for _, want := range []string{"Summary", "adds", "cache", "one", "two", "x := 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in output:\n%s", want, got)
		}
	}
	if plain[0] == "" || plain[len(plain)-1] == "" {
		t.Errorf("blank edge lines:\n%q", plain)
	}
	if _, ok := m.mdCache[mdKey{strings.TrimSpace(src), 40}]; !ok {
		t.Error("render wasn't cached")
	}
}
