package diffview

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

func rangeFiles() []diff.File {
	return []diff.File{file("a.go", diff.Modified, "@@ -1,4 +1,5 @@\n one\n-two\n+TWO\n+two-b\n three\n four\n")}
}

func loadRange(t *testing.T) Model {
	t.Helper()
	m := loadDrafts(t, &state.Drafts{Dir: t.TempDir()}, nil)
	m.opts.Provider = fakeProvider{files: rangeFiles()}
	m.setFiles(rangeFiles())
	return m
}

func TestRangeComment(t *testing.T) {
	m := loadRange(t)
	m = gotoLine(t, m, "TWO")
	m = press(m, "v", "j", "j") // TWO, two-b, three
	if !strings.Contains(plain(m), "-- VISUAL --") {
		t.Error("visual footer missing")
	}
	if strings.Count(plain(m), "▌") != 2 { // the cursor row is drawn reversed instead
		t.Errorf("selection markers:\n%s", plain(m))
	}
	m = press(m, "c")
	if m.visual || m.composer == nil || !strings.Contains(plain(m), "Comment on a.go:2–4 (new)") {
		t.Fatalf("range composer:\n%s", plain(m))
	}
	m = typeKeys(m, "these three")
	m, _ = m.Update(ctrl('s'))
	p := m.review.Drafts[0].Position
	if p.StartLine != 2 || p.Line != 4 || p.StartSide != forge.SideNew || !p.IsRange() {
		t.Errorf("pos = %+v", p)
	}
	if !strings.Contains(plain(m), "lines 2–4") {
		t.Error("draft header should show the range")
	}
}

func TestRangeMustStayInHunk(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	m.opts.Drafts = &state.Drafts{Dir: t.TempDir()}
	m = gotoLine(t, m, "\tnew()")
	m = press(m, "v", "j", "j") // crosses into the next hunk
	m = press(m, "c")
	if m.composer != nil || !strings.Contains(plain(m), "A range must stay within one hunk") {
		t.Errorf("cross-hunk range:\n%s", plain(m))
	}
	m = press(m, "esc")
	if m.visual {
		t.Error("esc should end the selection")
	}
}

func TestSuggestion(t *testing.T) {
	m := loadRange(t)
	m = gotoLine(t, m, "two") // removed line selected first...
	m = press(m, "v", "j", "j")
	m = press(m, "C")
	body := m.composer.ta.Value()
	if body != "```suggestion\nTWO\ntwo-b\n```\n" {
		t.Errorf("suggestion body = %q (removed lines must not be suggested)", body)
	}
	if !strings.Contains(plain(m), "Suggest a change to a.go") {
		t.Error("title")
	}
	// Prefilled text counts as unsaved: esc asks first.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.composer == nil {
		t.Error("esc on a prefilled suggestion should confirm")
	}
	m, _ = m.Update(ctrl('s'))
	if !strings.Contains(plain(m), "suggestion") {
		t.Error("draft should be tagged as a suggestion")
	}

	// A selection ending on a removed line can't be a suggestion.
	m = gotoLine(t, m, "two")
	m = press(m, "C")
	if m.composer != nil || !strings.Contains(plain(m), "Suggestions replace lines of the new version") {
		t.Error("suggesting on a removed line should be refused")
	}
}

func TestPreviewAndEditor(t *testing.T) {
	m := loadRange(t)
	m = gotoLine(t, m, "one")
	m = press(m, "c")
	m = typeKeys(m, "**bold** text")
	m, _ = m.Update(ctrl('p'))
	v := plain(m)
	if !strings.Contains(v, "bold text") || strings.Contains(v, "**bold**") || !strings.Contains(v, "ctrl+p edit") {
		t.Errorf("preview:\n%s", v)
	}
	m = typeKeys(m, "zzz") // ignored while previewing
	m, _ = m.Update(ctrl('p'))
	if m.composer.ta.Value() != "**bold** text" {
		t.Errorf("value = %q", m.composer.ta.Value())
	}

	if cmd := m.openEditor(); cmd == nil {
		t.Fatal("ctrl+e should return an exec command")
	}
	m, _ = m.Update(editorDoneMsg{text: "from the editor"})
	if m.composer.ta.Value() != "from the editor" {
		t.Errorf("editor text not applied: %q", m.composer.ta.Value())
	}
	m, _ = m.Update(editorDoneMsg{err: errors.New("exit status 1")})
	if !strings.Contains(plain(m), "Editor failed: exit status 1") || m.composer.ta.Value() != "from the editor" {
		t.Error("editor failure should keep the text and explain")
	}
}

func TestEditorCommand(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "code --wait")
	if got := strings.Join(editorCommand(), " "); got != "code --wait" {
		t.Errorf("got %q", got)
	}
	t.Setenv("VISUAL", "nvim")
	if got := strings.Join(editorCommand(), " "); got != "nvim" {
		t.Errorf("VISUAL should win, got %q", got)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if got := strings.Join(editorCommand(), " "); got != "vi" {
		t.Errorf("default = %q", got)
	}
}
