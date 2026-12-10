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
