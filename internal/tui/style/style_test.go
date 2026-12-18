package style

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestFaintLeavesSpacesPlain(t *testing.T) {
	got := Dim("   12 x  ")
	if ansi.Strip(got) != "   12 x  " {
		t.Fatalf("text changed: %q", ansi.Strip(got))
	}
	// Every faint sequence must cover only non-space text.
	for _, part := range strings.Split(got, "\x1b[2m")[1:] {
		text := ansi.Strip(strings.SplitN(part, "\x1b[m", 2)[0])
		if strings.Contains(text, " ") {
			t.Errorf("faint run contains a space: %q (in %q)", text, got)
		}
	}
	if !strings.HasPrefix(got, "   ") {
		t.Errorf("leading spaces should be unstyled: %q", got)
	}
	if Faint(lipgloss.NewStyle(), "") != "" {
		t.Error("empty input")
	}
}

func TestTitleBar(t *testing.T) {
	got := ansi.Strip(TitleBar("o/r#7 Title", "open", 40))
	if ansi.StringWidth(got) != 40 || !strings.HasPrefix(got, " breview   o/r#7 Title") || !strings.HasSuffix(got, "open ") {
		t.Errorf("got %q", got)
	}
	long := ansi.Strip(TitleBar(strings.Repeat("x", 80), "open", 40))
	if ansi.StringWidth(long) > 40 || !strings.HasSuffix(long, "open ") || !strings.Contains(long, "…") {
		t.Errorf("long title: %q", long)
	}
	if narrow := ansi.Strip(TitleBar("o/r#7 Title", "updated 2m ago", 20)); ansi.StringWidth(narrow) > 20 || strings.Contains(narrow, "updated") {
		t.Errorf("narrow: %q", narrow)
	}
}

func TestHints(t *testing.T) {
	got := ansi.Strip(Hints("q back · j/k move · ? help"))
	if got != " q back  j/k move  ? help" {
		t.Errorf("got %q", got)
	}
}

func TestSection(t *testing.T) {
	if got := ansi.Strip(Section("Checks", 12)); got != "Checks ─────" {
		t.Errorf("got %q", got)
	}
}
