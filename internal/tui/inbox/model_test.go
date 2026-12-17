package inbox

import (
	"context"
	"errors"
	"fmt"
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
	for _, want := range []string{"Review requested 2", "updated 2m ago", "o/a#1", "@alice", "1h", "3d", "work"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "o/a#1") > strings.Index(out, "o/b#2") {
		t.Error("most recently updated should be first")
	}
}

func own(st forge.ReviewState, outdated bool) *forge.OwnReview {
	return &forge.OwnReview{State: st, Outdated: outdated}
}

func TestMarksMyReview(t *testing.T) {
	var items []forge.ChangeSummary
	for i, r := range []*forge.OwnReview{
		own(forge.ReviewApproved, false),
		own(forge.ReviewApproved, true),
		own(forge.ReviewChangesRequested, false),
		own(forge.ReviewPending, false),
		nil,
	} {
		it := change("work", fmt.Sprintf("o/%c", 'a'+i), int64(i+1), time.Duration(i+1)*time.Hour)
		it.MyReview = r
		items = append(items, it)
	}
	m := newModel(snapshot(items...), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20}, key("a")) // show approved
	out := plain(m)
	for _, want := range []string{"✓  Change o/a", "✓↻ Change o/b", "✗  Change o/c", "○  Change o/d", "   Change o/e"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
}

func TestLooksUpReviewsAfterRefresh(t *testing.T) {
	fresh := snapshot(change("work", "o/a", 1, time.Hour), change("work", "o/b", 2, 2*time.Hour))
	block := make(chan struct{})
	m := New(Options{
		Fetch: func(context.Context) data.Snapshot { return fresh },
		Now:   func() time.Time { return t0 },
		Lookup: func(_ context.Context, ref forge.ChangeRef, _ bool) (data.Lookup, error) {
			<-block
			if ref.Number == 2 {
				return data.Lookup{}, errors.New("boom")
			}
			return data.Lookup{Review: own(forge.ReviewApproved, true)}, nil
		},
	})
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})
	m, cmd := send(t, m, fetchedMsg{fresh})
	if cmd == nil {
		t.Fatal("want lookup commands")
	}
	out := plain(m)
	if !strings.Contains(out, "checking reviews 0/2") || !strings.Contains(out, spinnerFrames[0]+"  Change o/a") {
		t.Errorf("want loading state:\n%s", out)
	}
	close(block)
	m, _ = send(t, m,
		lookupMsg{gen: m.gen, ref: fresh.Results[0].Items[0].Ref, res: data.Lookup{Review: own(forge.ReviewApproved, true)}},
		lookupMsg{gen: m.gen - 1, ref: fresh.Results[0].Items[1].Ref, res: data.Lookup{Review: own(forge.ReviewApproved, false)}}, // stale
	)
	if out := plain(m); !strings.Contains(out, "✓↻ Change o/a") || !strings.Contains(out, "checking reviews 1/2") {
		t.Errorf("after first lookup:\n%s", out)
	}
	m, _ = send(t, m, lookupMsg{gen: m.gen, ref: fresh.Results[0].Items[1].Ref, err: errors.New("boom")})
	out = plain(m)
	if !strings.Contains(out, "?  Change o/b") || strings.Contains(out, "checking reviews") {
		t.Errorf("after failed lookup:\n%s", out)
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
	if !strings.Contains(plain(m), "Loading…") {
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

func TestReviewMarksAreColored(t *testing.T) {
	a := change("work", "o/a", 1, time.Hour)
	a.MyReview = own(forge.ReviewApproved, true)
	b := change("work", "o/b", 2, 2*time.Hour)
	b.MyReview = own(forge.ReviewChangesRequested, false)
	m := newModel(snapshot(a, b), nil) // o/a is selected
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})
	raw := m.View().Content
	for _, want := range []string{
		approvedStyle.Background(m.selBG()).Render("✓") + outdatedStyle.Background(m.selBG()).Render("↻"), // selected row keeps its colors
		changesStyle.Render("✗"),
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("view missing colored %q", ansi.Strip(want))
		}
	}
	if approvedStyle.Render("✓") == "✓" {
		t.Error("styles render no color")
	}
}

func TestMineTab(t *testing.T) {
	mine := change("work", "o/mine", 9, time.Minute)
	mine.Author = "me"
	snap := snapshot(change("work", "o/a", 1, time.Hour))
	snap.Results[0].Authored = []forge.ChangeSummary{mine}
	var authored []int64
	m := New(Options{
		Initial: snap,
		Fetch:   func(context.Context) data.Snapshot { return snap },
		Now:     func() time.Time { return t0 },
		Lookup: func(_ context.Context, ref forge.ChangeRef, a bool) (data.Lookup, error) {
			if a {
				authored = append(authored, ref.Number)
			}
			return data.Lookup{Review: own(forge.ReviewApproved, false)}, nil
		},
	})
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})
	if out := plain(m); !strings.Contains(out, "Review requested 1   Mine 1") || strings.Contains(out, "o/mine") {
		t.Errorf("review list:\n%s", out)
	}
	m, _ = send(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if out := plain(m); !strings.Contains(out, "o/mine#9") || strings.Contains(out, "o/a#1") {
		t.Errorf("mine list:\n%s", out)
	}
	_, cmd := send(t, m, key("enter"))
	if om, ok := cmd().(OpenMsg); !ok || om.Summary.Ref.Number != 9 {
		t.Errorf("enter opened %#v", om)
	}

	_, cmd = send(t, m, fetchedMsg{snap})
	drain(cmd)
	if len(authored) != 1 || authored[0] != 9 {
		t.Errorf("authored lookups = %v", authored)
	}

	m, _ = send(t, m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if !strings.Contains(plain(m), "o/a#1") {
		t.Error("shift+tab should switch back")
	}
}

func TestMineEmptyState(t *testing.T) {
	m := newModel(snapshot(change("work", "o/a", 1, time.Hour)), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20}, tea.KeyPressMsg{Code: tea.KeyTab})
	if out := plain(m); strings.Contains(out, "o/a#1") || !strings.Contains(out, "Mine 0") {
		t.Errorf("view:\n%s", out)
	}
}

// drain runs cmd and any batched commands it returns, discarding the
// messages.
func drain(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if b, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range b {
			drain(c)
		}
	}
}

func TestShowsUpdateNotice(t *testing.T) {
	m := New(Options{
		Fetch:       func(context.Context) data.Snapshot { return data.Snapshot{} },
		Now:         func() time.Time { return t0 },
		CheckUpdate: func(context.Context) string { return "Updated breview v1.3.0 → v1.4.0; restart to use it" },
	})
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20}, updateMsg{m.opts.CheckUpdate(context.Background())})
	if out := plain(m); !strings.Contains(out, "⬆ Updated breview v1.3.0 → v1.4.0") {
		t.Errorf("notice missing:\n%s", out)
	}
}

func TestLineCounts(t *testing.T) {
	a := change("work", "o/a", 1, time.Hour)
	a.Lines = &forge.LineStats{Additions: 1234, Deletions: 5}
	b := change("work", "o/b", 2, 2*time.Hour)
	b.Lines = &forge.LineStats{Additions: 7, Deletions: 89}
	c := change("work", "o/c", 3, 3*time.Hour) // not looked up yet
	m := newModel(snapshot(a, b, c), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	out := plain(m)
	// Additions right-aligned, deletions left-aligned, unknown blank.
	for _, want := range []string{"+1234 −5  ▮▮▮ @alice", "   +7 −89 ▮▮▯ @alice", "              @alice"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	if raw := m.View().Content; !strings.Contains(raw, addStyle.Render("   +7")) || !strings.Contains(raw, delStyle.Render("−89")) {
		t.Errorf("counts not colored:\n%q", raw)
	}

	// No sizes known: no column, so the author sits where it did before.
	col := func(view string) int {
		for _, l := range strings.Split(view, "\n") {
			if i := strings.Index(l, "@alice"); i >= 0 {
				return ansi.StringWidth(l[:i])
			}
		}
		return -1
	}
	withCol := col(out)
	m = newModel(snapshot(c), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	if noCol := col(plain(m)); withCol != noCol {
		t.Errorf("author column moved (%d vs %d): the title should give up the space", withCol, noCol)
	}
}

func TestHidesApprovedByDefault(t *testing.T) {
	done := change("work", "o/done", 1, time.Hour)
	done.MyReview = own(forge.ReviewApproved, false)
	pushed := change("work", "o/pushed", 2, 2*time.Hour) // approved, then new commits
	pushed.MyReview = own(forge.ReviewApproved, true)
	todo := change("work", "o/todo", 3, 3*time.Hour)
	mine := change("work", "o/mine", 9, time.Minute)
	mine.MyReview = own(forge.ReviewApproved, false) // others approved it
	snap := snapshot(done, pushed, todo)
	snap.Results[0].Authored = []forge.ChangeSummary{mine}

	m := newModel(snap, nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	out := plain(m)
	if strings.Contains(out, "o/done") || !strings.Contains(out, "o/pushed") || !strings.Contains(out, "o/todo") {
		t.Errorf("approved change should be hidden, re-pushed one shown:\n%s", out)
	}
	if !strings.Contains(out, "Review requested 2") || !strings.Contains(out, "1 approved hidden (a)") {
		t.Errorf("want count and hint:\n%s", out)
	}

	m, _ = send(t, m, key("down"), key("a")) // on o/todo, show approved
	out = plain(m)
	if !strings.Contains(out, "o/done") || !strings.Contains(out, "Review requested 3") || !strings.Contains(out, "showing approved (a)") {
		t.Errorf("a should show approved:\n%s", out)
	}
	if it, _ := m.selected(); it.Ref.Repo != "o/todo" {
		t.Errorf("cursor moved to %s", it.Ref.Repo)
	}
	m, _ = send(t, m, key("a"))
	if out := plain(m); strings.Contains(out, "o/done") {
		t.Errorf("a again should hide:\n%s", out)
	}

	// Mine isn't filtered: approved changes of your own still need merging.
	m, _ = send(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if out := plain(m); !strings.Contains(out, "o/mine") || strings.Contains(out, "approved hidden") {
		t.Errorf("mine list:\n%s", out)
	}
}

func TestEverythingApprovedSaysSo(t *testing.T) {
	done := change("work", "o/done", 1, time.Hour)
	done.MyReview = own(forge.ReviewApproved, false)
	m := newModel(snapshot(done), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	if out := plain(m); !strings.Contains(out, "Nothing is waiting for your review. (1 you approved hidden · a to show)") {
		t.Errorf("empty state:\n%s", out)
	}
}

func TestApprovalHidesAfterLookup(t *testing.T) {
	fresh := snapshot(change("work", "o/a", 1, time.Hour), change("work", "o/b", 2, 2*time.Hour))
	m := New(Options{
		Fetch: func(context.Context) data.Snapshot { return fresh },
		Now:   func() time.Time { return t0 },
		Lookup: func(context.Context, forge.ChangeRef, bool) (data.Lookup, error) {
			return data.Lookup{}, nil
		},
	})
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20}, fetchedMsg{fresh})
	m, _ = send(t, m, lookupMsg{gen: m.gen, ref: fresh.Results[0].Items[0].Ref, res: data.Lookup{Review: own(forge.ReviewApproved, false)}})
	if out := plain(m); strings.Contains(out, "o/a#1") || !strings.Contains(out, "o/b#2") {
		t.Errorf("o/a should hide once its approval is known:\n%s", out)
	}
}

func TestPolishedLayout(t *testing.T) {
	a := change("work", "o/a", 1, time.Hour)
	a.Lines = &forge.LineStats{Additions: 10, Deletions: 2}
	b := change("work", "o/b", 2, 2*time.Hour)
	b.Draft = true
	m := newModel(snapshot(a, b), nil)
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})
	out := plain(m)
	for _, want := range []string{"CHANGE", "TITLE", "SIZE", "AUTHOR", "AGE", "ACCOUNT", "▌ o/a#1", "draft · Change o/b", "enter open", "─────"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	// The selected row is highlighted across the whole width.
	for _, l := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(ansi.Strip(l), "o/a#1") {
			if w := ansi.StringWidth(l); w != 100 {
				t.Errorf("selected row is %d wide, want 100", w)
			}
			if !strings.Contains(l, "48;5;254") { // the light theme's selection background
				t.Errorf("selected row has no background: %q", l)
			}
		}
	}
	// Nothing wraps on a narrow terminal.
	m, _ = send(t, m, tea.WindowSizeMsg{Width: 50, Height: 12})
	for _, l := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(l); w > 50 {
			t.Errorf("line %d wide on a 50-column terminal: %q", w, ansi.Strip(l))
		}
	}
}

func TestSizeClass(t *testing.T) {
	for n, want := range map[int]int{0: 1, 50: 1, 51: 2, 500: 2, 501: 3, 5000: 3} {
		if got := sizeClass(&forge.LineStats{Additions: n}); got != want {
			t.Errorf("%d lines: class %d, want %d", n, got, want)
		}
	}
}
