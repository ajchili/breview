package diffview

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

func loadDrafts(t *testing.T, store *state.Drafts, threads []forge.Thread) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref7, Title: "Add thing"},
		Change:   &forge.Change{HeadSHA: "abc123"},
		Provider: fakeProvider{files: sampleFiles(), threads: threads},
		Collapse: config.DefaultCollapse,
		Width:    140, Height: 40,
		Drafts: store,
		Now:    func() time.Time { return t0 },
	})
	return run(m, m.Init())
}

func ctrl(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl} }

func gotoLine(t *testing.T, m Model, text string) Model {
	t.Helper()
	for i, r := range m.rows {
		if r.kind == rowLine && r.line.Text == text {
			m.cursor = i
			m.clamp()
			return m
		}
	}
	t.Fatalf("line %q not found", text)
	return m
}

func TestDraftCommentLifecycle(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	m := loadDrafts(t, store, nil)
	m = gotoLine(t, m, "\tnew()")
	m = press(m, "c")
	if m.composer == nil || !strings.Contains(plain(m), "Comment on internal/cli/auth.go:11 (new)") {
		t.Fatalf("composer not open:\n%s", plain(m))
	}
	// Keys go to the composer, not navigation (q must not leave).
	m = typeKeys(m, "quick nit")
	m, _ = m.Update(ctrl('s'))
	if m.composer != nil {
		t.Fatal("ctrl+s should close the composer")
	}

	p, err := store.Load(ref7)
	if err != nil || len(p.Drafts) != 1 {
		t.Fatalf("store = %+v, %v", p, err)
	}
	d := p.Drafts[0]
	if d.Body != "quick nit" || d.Position == nil || *d.Position != (forge.Position{Path: "internal/cli/auth.go", OldPath: "internal/cli/auth.go", Side: forge.SideNew, Line: 11}) || p.HeadSHA != "abc123" {
		t.Errorf("draft = %+v (head %s)", d, p.HeadSHA)
	}
	v := plain(m)
	for _, want := range []string{"✎ pending", "quick nit", "1 pending", "✎ 1"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q", want)
		}
	}
	// The draft sits right after its line.
	i := m.cursor
	for m.rows[i].kind != rowLine || m.rows[i].line.Text != "\tnew()" {
		i--
	}
	if m.rows[i+1].kind != rowDraft {
		t.Errorf("row after the line = %+v", m.rows[i+1])
	}

	// Edit it.
	m.cursor = i + 1
	m = press(m, "e")
	m = typeKeys(m, "!")
	m, _ = m.Update(ctrl('s'))
	if p, _ := store.Load(ref7); p.Drafts[0].Body != "quick nit!" || len(p.Drafts) != 1 {
		t.Errorf("after edit = %+v", p.Drafts)
	}

	// Reopening shows it; deleting removes the file.
	m2 := loadDrafts(t, store, nil)
	if len(m2.review.Drafts) != 1 {
		t.Fatal("drafts not reloaded")
	}
	for i, r := range m2.rows {
		if r.kind == rowDraft {
			m2.cursor = i
			break
		}
	}
	m2 = press(m2, "D")
	if p, _ := store.Load(ref7); !p.Empty() {
		t.Errorf("after delete = %+v", p)
	}
}

func TestDraftReplyAndCancel(t *testing.T) {
	store := &state.Drafts{Dir: t.TempDir()}
	threads := []forge.Thread{{ID: "t1", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11,
		Comments: []forge.Comment{{Author: "bob", Body: "why?"}}}}
	m := loadDrafts(t, store, threads)
	m = press(m, "n") // onto the thread
	m = press(m, "r")
	if m.composer == nil || !strings.Contains(plain(m), "Reply to @bob") {
		t.Fatalf("reply composer:\n%s", plain(m))
	}
	m = typeKeys(m, "because")
	// esc with text asks first; second esc discards.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.composer == nil || !strings.Contains(plain(m), "esc again to discard") {
		t.Fatal("first esc should confirm")
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.composer != nil || len(m.review.Drafts) != 0 {
		t.Fatal("second esc should discard")
	}

	m = press(m, "r")
	m = typeKeys(m, "because")
	m, _ = m.Update(ctrl('s'))
	d := m.review.Drafts[0]
	if d.Kind != forge.DraftReply || d.ThreadID != "t1" {
		t.Errorf("reply = %+v", d)
	}
	// Reply shows under the thread.
	var sawThread bool
	for _, r := range m.rows {
		if r.kind == rowThread {
			sawThread = true
		}
		if r.kind == rowDraft && !sawThread {
			t.Fatal("reply drawn before its thread")
		}
	}
	if !strings.Contains(plain(m), "✎ pending reply") {
		t.Error("reply header missing")
	}
}

func TestCommentNeedsALine(t *testing.T) {
	m := loadDrafts(t, &state.Drafts{Dir: t.TempDir()}, nil)
	m.cursor = 0 // file header
	m = press(m, "c")
	if m.composer != nil || !strings.Contains(plain(m), "Move to a diff line") {
		t.Error("c on a header should explain")
	}
	m = press(m, "r")
	if m.composer != nil {
		t.Error("r off a thread should not open")
	}
}

func TestDeletedLineCommentsOnOldSide(t *testing.T) {
	m := loadDrafts(t, &state.Drafts{Dir: t.TempDir()}, nil)
	m = gotoLine(t, m, "\told()")
	m = press(m, "c")
	m = typeKeys(m, "x")
	m, _ = m.Update(ctrl('s'))
	if p := m.review.Drafts[0].Position; p.Side != forge.SideOld || p.Line != 11 {
		t.Errorf("pos = %+v", p)
	}
}
