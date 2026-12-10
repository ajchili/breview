package tui

import (
	"context"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
	"github.com/ajchili/breview/internal/tui/inbox"
)

type fakeProvider struct{}

func (fakeProvider) Account() config.Account { return config.Account{Name: "work"} }
func (fakeProvider) ListReviewRequested(context.Context) ([]forge.ChangeSummary, error) {
	return nil, nil
}
func (fakeProvider) GetChange(_ context.Context, ref forge.ChangeRef) (*forge.Change, error) {
	return &forge.Change{
		ChangeSummary: forge.ChangeSummary{Ref: ref, Title: "Detail title", Author: "alice"},
		Body:          "Detail body",
		State:         forge.StateOpen,
		HeadSHA:       "h",
	}, nil
}
func (fakeProvider) GetChecks(context.Context, forge.ChangeRef, string) ([]forge.Check, error) {
	return nil, nil
}
func (fakeProvider) GetDiff(context.Context, forge.ChangeRef) ([]diff.File, error) {
	hunks, _ := diff.ParseHunks("@@ -1 +1 @@\n-old line\n+new line\n")
	return []diff.File{{OldPath: "main.go", NewPath: "main.go", Status: diff.Modified, Hunks: hunks, Additions: 1, Deletions: 1}}, nil
}

// drive runs a command chain to completion, feeding results back into m.
func drive(m Model, cmd tea.Cmd) Model {
	for i := 0; cmd != nil && i < 20; i++ {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				m = drive(m, c)
			}
			return m
		}
		var tm tea.Model
		tm, cmd = m.Update(msg)
		m = tm.(Model)
	}
	return m
}

func TestOpenDetailAndBack(t *testing.T) {
	item := forge.ChangeSummary{
		Ref:       forge.ChangeRef{Account: "work", Repo: "o/r", Number: 1},
		Title:     "Inbox title",
		UpdatedAt: time.Now(),
	}
	snap := data.Snapshot{Results: []data.AccountResult{{Account: "work", Items: []forge.ChangeSummary{item}, FetchedAt: time.Now()}}}
	m := New(Options{
		Providers: map[string]forge.Provider{"work": fakeProvider{}},
		Inbox:     inbox.Options{Initial: snap, Fetch: func(context.Context) data.Snapshot { return snap }},
	})
	tm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = tm.(Model)

	tm, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = drive(tm.(Model), cmd)
	if m.detail == nil {
		t.Fatal("enter should open the detail view")
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "Detail title") || !strings.Contains(out, "Detail body") {
		t.Errorf("detail view:\n%s", out)
	}

	// d opens the diff; q returns to the detail view.
	tm, cmd = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = drive(tm.(Model), cmd)
	if m.diff == nil {
		t.Fatal("d should open the diff view")
	}
	out = ansi.Strip(m.View().Content)
	if !strings.Contains(out, "main.go") || !strings.Contains(out, "+new line") {
		t.Errorf("diff view:\n%s", out)
	}
	tm, cmd = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = drive(tm.(Model), cmd)
	if m.diff != nil || m.detail == nil {
		t.Fatal("q in diff should return to the detail view")
	}

	tm, cmd = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = drive(tm.(Model), cmd)
	if m.detail != nil {
		t.Fatal("q in detail should return to the inbox, not quit")
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Inbox title") {
		t.Error("inbox should be visible again")
	}
	if !m.View().AltScreen {
		t.Error("app should use the alternate screen")
	}
}
func (fakeProvider) ListThreads(context.Context, forge.ChangeRef) ([]forge.Thread, error) {
	return nil, nil
}

func TestThemeSetting(t *testing.T) {
	white := tea.BackgroundColorMsg{Color: color.White}
	black := tea.BackgroundColorMsg{Color: color.Black}

	auto := New(Options{})
	tm, _ := auto.Update(white)
	if tm.(Model).dark {
		t.Error("auto should follow a light terminal")
	}

	dark := New(Options{Theme: config.ThemeDark})
	tm, _ = dark.Update(white)
	if !tm.(Model).dark {
		t.Error("theme: dark must ignore the terminal")
	}

	light := New(Options{Theme: config.ThemeLight})
	if light.dark {
		t.Error("theme: light should start light")
	}
	tm, _ = light.Update(black)
	if tm.(Model).dark {
		t.Error("theme: light must ignore the terminal")
	}
}
