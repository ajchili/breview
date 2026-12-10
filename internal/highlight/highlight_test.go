package highlight

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestLinePreservesTextAndAddsColor(t *testing.T) {
	h := New(true)
	src := `func main() { fmt.Println("hi") // greet`
	out := h.Line("main.go", src, nil)
	if got := ansi.Strip(out); got != src {
		t.Errorf("text changed: %q", got)
	}
	if !strings.Contains(out, "\x1b[") {
		t.Error("expected ANSI color codes for Go code")
	}
}

func TestUnknownFileTypeIsPlain(t *testing.T) {
	h := New(false)
	out := h.Line("notes.unknownext", "just text", nil)
	if out != "just text" {
		t.Errorf("got %q", out)
	}
}

func TestBackgroundAppliesToUnknownTypes(t *testing.T) {
	h := New(true)
	out := h.Line("x.unknownext", "text", lipgloss.Color("#123456"))
	if ansi.Strip(out) != "text" || out == "text" {
		t.Errorf("background not applied: %q", out)
	}
}

func TestLightAndDarkDiffer(t *testing.T) {
	src := `const x = "s"`
	if New(true).Line("a.js", src, nil) == New(false).Line("a.js", src, nil) {
		t.Error("light and dark schemes should differ")
	}
}
