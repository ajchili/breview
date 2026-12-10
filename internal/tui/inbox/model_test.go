package inbox

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/forge"
	data "github.com/ajchili/breview/internal/inbox"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func change(acct, repo string, n int64, ago time.Duration) forge.ChangeSummary {
	return forge.ChangeSummary{
		Ref:       forge.ChangeRef{Account: acct, Host: "h", Repo: repo, Number: n},
		Title:     "Change " + repo,
		Author:    "alice",
		URL:       "https://h/" + repo,
		UpdatedAt: t0.Add(-ago),
	}
}

func snapshot(items ...forge.ChangeSummary) data.Snapshot {
	return data.Snapshot{Results: []data.AccountResult{{Account: "work", Items: items, FetchedAt: t0.Add(-2 * time.Minute)}}}
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

func send(t *testing.T, m Model, msgs ...tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, msg := range msgs {
		var tm tea.Model
		tm, cmd = m.Update(msg)
		m = tm.(Model)
	}
	return m, cmd
}

func plain(m Model) string { return ansi.Strip(m.View().Content) }

func newModel(snap data.Snapshot, fetch func(context.Context) data.Snapshot) Model {
	if fetch == nil {
		fetch = func(context.Context) data.Snapshot { return snap }
	}
	return New(Options{Initial: snap, Fetch: fetch, Now: func() time.Time { return t0 }})
}

func TestRendersCachedItemsAndAge(t *testing.T) {
	m := newModel(snapshot(change("work", "o/a", 1, time.Hour), change("work", "o/b", 2, 3*24*time.Hour)), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})
	out := plain(m)
	for _, want := range []string{"Review requested (2)", "updated 2m ago", "o/a#1", "@alice", "1h", "3d", "work"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "o/a#1") > strings.Index(out, "o/b#2") {
		t.Error("most recently updated should be first")
	}
}

func TestNavigationAndOpen(t *testing.T) {
	var opened string
	m := newModel(snapshot(change("work", "o/a", 1, time.Minute), change("work", "o/b", 2, time.Hour)), nil)
	m.opts.OpenURL = func(u string) error { opened = u; return nil }

	m, _ = send(t, m, key("j"))
	if m.cursor != 1 {
		t.Fatalf("cursor = %d", m.cursor)
	}
	m, _ = send(t, m, key("down")) // clamped at end
	if m.cursor != 1 {
		t.Fatalf("cursor should clamp, got %d", m.cursor)
	}
	_, cmd := send(t, m, key("enter"))
	if cmd == nil {
		t.Fatal("enter should return a command")
	}
	if om, ok := cmd().(OpenMsg); !ok || om.Summary.Ref.Repo != "o/b" {
		t.Fatalf("enter should emit OpenMsg for o/b, got %#v", om)
	}
	m, cmd = send(t, m, key("o"))
	if cmd == nil {
		t.Fatal("o should return an open command")
	}
	m, _ = send(t, m, cmd())
	if opened != "https://h/o/b" {
		t.Errorf("opened %q", opened)
	}
	m, _ = send(t, m, key("g"))
	if m.cursor != 0 {
		t.Errorf("g should go to top")
	}
}

func TestRefreshMergesAndKeepsSelection(t *testing.T) {
	a, b := change("work", "o/a", 1, time.Hour), change("work", "o/b", 2, 2*time.Hour)
	fresh := change("work", "o/new", 3, 0)
	m := newModel(snapshot(a, b), func(context.Context) data.Snapshot {
		return data.Snapshot{Results: []data.AccountResult{{Account: "work", Items: []forge.ChangeSummary{a, b, fresh}, FetchedAt: t0}}}
	})
	m, _ = send(t, m, key("j")) // select o/b
	m, cmd := send(t, m, key("r"))
	if !m.refreshing || cmd == nil {
		t.Fatal("r should start a refresh")
	}
	if !strings.Contains(plain(m), "refreshing…") {
		t.Error("header should show refreshing")
	}
	m, _ = send(t, m, cmd())
	if m.refreshing || len(m.items) != 3 {
		t.Fatalf("refreshing=%v items=%d", m.refreshing, len(m.items))
	}
	if m.items[m.cursor].Ref.Repo != "o/b" {
		t.Errorf("selection moved to %s", m.items[m.cursor].Ref)
	}
}

func TestFailedAccountShowsErrorAndKeepsItems(t *testing.T) {
	a := change("work", "o/a", 1, time.Hour)
	m := newModel(snapshot(a), func(context.Context) data.Snapshot {
		return data.Snapshot{Results: []data.AccountResult{{Account: "work", Err: "HTTP 401"}}}
	})
	m, cmd := send(t, m, key("r"))
	m, _ = send(t, m, cmd())
	out := plain(m)
	if !strings.Contains(out, "work: HTTP 401") || !strings.Contains(out, "o/a#1") {
		t.Errorf("view:\n%s", out)
	}
}

func TestEmptyStates(t *testing.T) {
	m := newModel(data.Snapshot{}, nil)
	m, _ = send(t, m, key("r"))
	if !strings.Contains(plain(m), "Loading review requests") {
		t.Errorf("view:\n%s", plain(m))
	}
	m.refreshing = false
	if !strings.Contains(plain(m), "Nothing is waiting") {
		t.Errorf("view:\n%s", plain(m))
	}
}

func TestScrollKeepsCursorVisible(t *testing.T) {
	var items []forge.ChangeSummary
	for i := range 30 {
		items = append(items, change("work", "o/r", int64(i+1), time.Duration(i)*time.Minute))
	}
	m := newModel(snapshot(items...), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 10}, key("G"))
	out := plain(m)
	if !strings.Contains(out, "o/r#30") || strings.Contains(out, "o/r#1 ") {
		t.Errorf("view after G:\n%s", out)
	}
	if lines := strings.Count(m.View().Content, "\n") + 1; lines > 10 {
		t.Errorf("view has %d lines for height 10", lines)
	}
}

func TestSortCycles(t *testing.T) {
	m := newModel(snapshot(change("work", "z/z", 1, 0), change("work", "a/a", 2, time.Hour)), nil)
	m, _ = send(t, m, key("s"))
	if m.sort != data.SortRepo || m.items[0].Ref.Repo != "a/a" {
		t.Errorf("sort=%v first=%s", m.sort, m.items[0].Ref)
	}
	if m.items[m.cursor].Ref.Repo != "z/z" {
		t.Error("selection should follow the item across re-sorts")
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:     "30s",
		5 * time.Minute:      "5m",
		3 * time.Hour:        "3h",
		50 * time.Hour:       "2d",
		20 * 24 * time.Hour:  "2w",
		90 * 24 * time.Hour:  "3mo",
		800 * 24 * time.Hour: "2y",
		-10 * time.Second:    "0s",
	} {
		if got := age(d); got != want {
			t.Errorf("age(%v) = %q, want %q", d, got, want)
		}
	}
}
