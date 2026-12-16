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

func TestNewStyle(t *testing.T) {
	if !StyleExists("dracula") || StyleExists("not-a-style") {
		t.Fatal("StyleExists")
	}
	if got := NewStyle("dracula", false).style.Name; got != "dracula" {
		t.Errorf("named style = %s", got)
	}
	if got := NewStyle("", true).style.Name; got != "github-dark" {
		t.Errorf("default dark = %s", got)
	}
	if got := NewStyle("bogus", false).style.Name; got != "github" {
		t.Errorf("unknown falls back = %s", got)
	}
}

func TestDetectByShebangAndExtension(t *testing.T) {
	cases := []struct {
		path, first, want string // want: lexer name, "" for none
	}{
		{"bin/deploy", "#!/usr/bin/env bash", "Bash"},
		{"bin/deploy", "#!/bin/sh -e", "Bash"},
		{"scripts/run", "#!/usr/bin/env -S VAR=1 python3 -u", "Python"},
		{"scripts/py", "#!/usr/bin/python3.12", "Python"},
		{"login", "#!/usr/bin/expect -f", "Tcl"},
		{"tool", "#!/usr/bin/env node", "JavaScript"},
		{"login.exp", "", "Tcl"},
		{"build.sh", "#!/usr/bin/env python3", "Bash"}, // the name wins
		{"notes", "just text", ""},
		{"empty", "#!", ""},
		{"weird", "#!/usr/bin/env -S", ""},
	}
	for _, c := range cases {
		h := New(true)
		h.Detect(c.path, c.first)
		got := ""
		if l := h.lexer(c.path); l != nil {
			got = l.Config().Name
		}
		if got != c.want {
			t.Errorf("%s %q: lexer %q, want %q", c.path, c.first, got, c.want)
		}
	}
}

func TestDetectAfterUnknownLine(t *testing.T) {
	// A line drawn before the first line was known doesn't stick.
	h := New(true)
	h.Line("bin/deploy", "echo hi", nil)
	h.Detect("bin/deploy", "#!/bin/bash")
	if !strings.Contains(h.Line("bin/deploy", `echo "hi"`, nil), "\x1b[") {
		t.Error("shebang script not highlighted")
	}
}
