package diffview

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/agent"
	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

func loadWithAnswers(t *testing.T, answers []state.Answer) (Model, *state.Answers) {
	t.Helper()
	store := &state.Answers{Dir: t.TempDir()}
	ref := forge.ChangeRef{Repo: "o/r", Number: 7}
	if err := store.Update(ref, func([]state.Answer) []state.Answer { return answers }); err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref, Title: "Add thing"},
		Change:   &forge.Change{HeadSHA: "head"},
		Provider: fakeProvider{sampleFiles(), nil, nil},
		Collapse: config.DefaultCollapse,
		Width:    140, Height: 80, Dark: true,
		Now:     func() time.Time { return t0 },
		Answers: store,
	})
	for _, c := range m.Init()().(tea.BatchMsg) {
		m, _ = m.Update(c())
	}
	return m, store
}

func TestAnswersRenderAtTheirLinesAndDismiss(t *testing.T) {
	m, store := loadWithAnswers(t, []state.Answer{
		{ID: "a1", Agent: "claude", Question: "why new()?", Text: "It replaces old(), which leaked.",
			Position: &forge.Position{Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11}, HeadSHA: "head", AskedAt: t0.Add(-2 * time.Minute)},
		{ID: "a2", Agent: "claude", Question: "", Text: "Adds auth.", HeadSHA: "older", AskedAt: t0},
		{ID: "a3", Agent: "claude", Question: "and y?", Pending: true,
			Position: &forge.Position{Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 51}},
	})
	out := plain(m)
	for _, want := range []string{
		"🤖 claude · 2m ago · internal/cli/auth.go:11 (new) · a follow up · D dismiss", "Q: why new()?", "It replaces old(), which leaked.",
		"🤖 claude · 0m ago · about the whole change · on an older commit", "Q: (explain this)",
		"Q: and y?", "thinking… keep reviewing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "+    new()") >= strings.Index(out, "Q: why new()?") {
		t.Error("answer should render after its line")
	}
	if strings.Index(out, "about the whole change") >= strings.Index(out, "▾ internal/cli/auth.go") {
		t.Error("whole-change answers go above the diff")
	}

	// D on an answer dismisses it and tells the app.
	for i, r := range m.rows {
		if r.kind == rowAnswer && m.answers[r.answer].ID == "a1" {
			m.cursor = i
			break
		}
	}
	m, cmd := m.Update(key("D"))
	if cmd == nil {
		t.Fatal("D should report the change")
	}
	if msg, ok := cmd().(agent.AnswersChanged); !ok || msg.Ref.Number != 7 {
		t.Fatalf("msg = %#v", msg)
	}
	m, _ = m.Update(agent.AnswersChanged{Ref: forge.ChangeRef{Repo: "o/r", Number: 7}})
	if got := store.Load(forge.ChangeRef{Repo: "o/r", Number: 7}); len(got) != 2 {
		t.Errorf("stored = %+v", got)
	}
	if strings.Contains(plain(m), "why new()?") {
		t.Error("dismissed answer still shown")
	}
}

func TestAskRequestCarriesTheLine(t *testing.T) {
	m, _ := loadWithAnswers(t, nil)
	for i, r := range m.rows {
		if r.kind == rowLine && r.line.New == 11 && m.files[r.file].Path() == "internal/cli/auth.go" {
			m.cursor = i
			break
		}
	}
	_, cmd := m.Update(key("a"))
	req, ok := cmd().(agent.Request)
	if !ok || req.Interactive || req.Position == nil || req.Position.Line != 11 || !strings.Contains(req.Focus, "auth.go, line 11 of the new version") {
		t.Errorf("req = %+v", req)
	}
	_, cmd = m.Update(key("A"))
	if req := cmd().(agent.Request); !req.Interactive {
		t.Error("A should be interactive")
	}
}

func TestFollowUpsRenderAsAConversation(t *testing.T) {
	pos := &forge.Position{Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11}
	ref := forge.ChangeRef{Repo: "o/r", Number: 7}
	m, store := loadWithAnswers(t, []state.Answer{
		{ID: "a1", Agent: "claude", Question: "why new()?", Text: "It replaces old().", Position: pos, Focus: "auth.go, line 11", HeadSHA: "head", AskedAt: t0},
		{ID: "b1", Agent: "claude", Question: "other", Text: "Other answer.", HeadSHA: "head", AskedAt: t0},
		{ID: "a2", Parent: "a1", Agent: "claude", Question: "does old() still exist?", Text: "No, it was removed.", Position: pos, HeadSHA: "head", AskedAt: t0},
		{ID: "a3", Parent: "a1", Agent: "claude", Question: "and callers?", Pending: true, Position: pos, AskedAt: t0},
	})
	out := plain(m)
	order := []string{"+    new()", "Q: why new()?", "It replaces old().", "── follow-up", "Q: does old() still exist?", "No, it was removed.", "Q: and callers?", "thinking…"}
	last := -1
	for _, want := range order {
		i := strings.Index(out, want)
		if i <= last {
			t.Fatalf("%q out of order (or missing) in:\n%s", want, out)
		}
		last = i
	}
	if strings.Count(out, "🤖 claude") != 2 {
		t.Errorf("want one header per conversation:\n%s", out)
	}

	// a on any part of the conversation follows up on it, at its line.
	for i, r := range m.rows {
		if r.kind == rowAnswer && m.answers[r.answer].ID == "a2" {
			m.cursor = i
			break
		}
	}
	_, cmd := m.Update(key("a"))
	req := cmd().(agent.Request)
	if req.Thread != "a1" || req.Position == nil || req.Position.Line != 11 || req.Focus != "auth.go, line 11" {
		t.Errorf("req = %+v", req)
	}
	if _, cmd = m.Update(key("A")); cmd().(agent.Request).Thread != "" {
		t.Error("A opens the full session, not a thread")
	}

	// D dismisses the whole conversation.
	m, cmd = m.Update(key("D"))
	cmd()
	if got := store.Load(ref); len(got) != 1 || got[0].ID != "b1" {
		t.Errorf("stored = %+v", got)
	}
}
