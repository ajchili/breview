package detail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

type fakeProvider struct {
	change    *forge.Change
	changeErr error
	checks    []forge.Check
	checksErr error
	gotSHA    string
	threads   []forge.Thread
}

func (f *fakeProvider) Account() config.Account { return config.Account{Name: "work", Username: "me"} }
func (f *fakeProvider) ListReviewRequested(context.Context) ([]forge.ChangeSummary, error) {
	return nil, nil
}
func (f *fakeProvider) GetChange(context.Context, forge.ChangeRef) (*forge.Change, error) {
	return f.change, f.changeErr
}
func (f *fakeProvider) GetChecks(_ context.Context, _ forge.ChangeRef, sha string) ([]forge.Check, error) {
	f.gotSHA = sha
	return f.checks, f.checksErr
}

var summary = forge.ChangeSummary{
	Ref:   forge.ChangeRef{Account: "work", Repo: "o/r", Number: 7},
	Title: "Add inbox",
	URL:   "https://h/o/r/pull/7",
}

func sampleChange() *forge.Change {
	return &forge.Change{
		ChangeSummary: forge.ChangeSummary{
			Ref: summary.Ref, Title: "Add inbox (fresh)", Author: "alice",
			CreatedAt: t0.Add(-48 * time.Hour), UpdatedAt: t0.Add(-3 * time.Hour),
		},
		Body:         "## Why\n\nBecause **reviews** matter.\n\n- one\n- two",
		State:        forge.StateOpen,
		SourceBranch: "feat/inbox",
		TargetBranch: "main",
		HeadSHA:      "abc123",
		Labels:       []string{"ui", "tui"},
		Additions:    120, Deletions: 30, ChangedFiles: 8,
		Reviewers: []forge.Reviewer{
			{Name: "me", State: forge.ReviewPending},
			{Name: "bob", State: forge.ReviewApproved},
			{Name: "carol", State: forge.ReviewChangesRequested},
			{Name: "core", Team: true, State: forge.ReviewPending},
		},
	}
}

// load drives the model through Init → change → checks.
func load(t *testing.T, p *fakeProvider, w, h int) Model {
	t.Helper()
	m := New(Options{Summary: summary, Provider: p, Now: func() time.Time { return t0 }, Width: w, Height: h, Dark: true})
	return drive(m, m.Init())
}

// drive runs cmd and everything it leads to, batches included.
func drive(m Model, cmd tea.Cmd) Model {
	for cmd != nil {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				m = drive(m, c)
			}
			return m
		}
		m, cmd = m.Update(msg)
	}
	return m
}

func plain(m Model) string { return ansi.Strip(m.View()) }

func TestRendersAllSections(t *testing.T) {
	p := &fakeProvider{change: sampleChange(), checks: []forge.Check{
		{Name: "build", Status: forge.CheckSuccess},
		{Name: "test", Status: forge.CheckFailure, Description: "2 tests failed"},
		{Name: "flaky", Status: forge.CheckFailure, Optional: true},
		{Name: "lint", Status: forge.CheckRunning},
	}}
	m := load(t, p, 100, 60)
	if p.gotSHA != "abc123" {
		t.Errorf("checks fetched for %q", p.gotSHA)
	}
	out := plain(m)
	for _, want := range []string{
		"o/r#7", "Add inbox (fresh)", "open",
		"@alice wants to merge feat/inbox → main",
		"opened 2d ago", "updated 3h ago", "+120 −30 in 8 files",
		" ui   tui ",
		"@me", "review pending (you)", "@bob", "approved", "changes requested", "team:core",
		"1 passed, 2 failed, 1 running",
		"2 tests failed", "allowed to fail",
		"Why", "reviews", "one",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q", want)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "passed") && (strings.Contains(l, "skipped") || strings.Contains(l, "pending")) {
			t.Errorf("categories with no checks should not be mentioned: %q", l)
		}
	}
	if strings.Contains(out, "**reviews**") {
		t.Error("markdown should be rendered, not raw")
	}
}

func TestLoadErrorsAndRetry(t *testing.T) {
	p := &fakeProvider{changeErr: errors.New("HTTP 404")}
	m := load(t, p, 80, 20)
	if !strings.Contains(plain(m), "Could not load: HTTP 404") {
		t.Fatalf("view:\n%s", plain(m))
	}
	p.change, p.changeErr = sampleChange(), nil
	p.checksErr = errors.New("forbidden")
	m, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if cmd == nil || !m.loading {
		t.Fatal("r should reload")
	}
	m = drive(m, cmd)
	out := plain(m)
	if !strings.Contains(out, "@alice") || !strings.Contains(out, "Could not load checks: forbidden") {
		t.Errorf("view:\n%s", out)
	}
}

func TestStaleResultsIgnored(t *testing.T) {
	p := &fakeProvider{change: sampleChange()}
	old := New(Options{Summary: summary, Provider: p, Width: 80, Height: 20})
	staleCmd := old.Init()
	m := New(Options{Summary: summary, Provider: p, Width: 80, Height: 20})
	m, _ = m.Update(staleCmd()) // result from the earlier view instance
	if m.change != nil || !m.loading {
		t.Error("result for a different view instance should be ignored")
	}
}

func TestScrollAndBack(t *testing.T) {
	c := sampleChange()
	c.Body = strings.Repeat("line\n\n", 100)
	m := load(t, &fakeProvider{change: c}, 80, 20)
	if !strings.Contains(plain(m), "%") {
		t.Error("long content should show a scroll percentage")
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if m.offset == 0 || m.offset != len(m.lines)-m.bodyRows() {
		t.Errorf("G should scroll to bottom, offset=%d", m.offset)
	}
	if lines := strings.Count(m.View(), "\n") + 1; lines != 20 {
		t.Errorf("view has %d lines, want 20", lines)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if _, ok := cmd().(BackMsg); !ok {
		t.Error("q should go back")
	}
}

func TestStateBadges(t *testing.T) {
	for _, tc := range []struct {
		mutate func(*forge.Change)
		want   string
	}{
		{func(c *forge.Change) { c.State = forge.StateMerged }, "merged"},
		{func(c *forge.Change) { c.State = forge.StateClosed }, "closed"},
		{func(c *forge.Change) { c.Draft = true }, "draft"},
	} {
		c := sampleChange()
		tc.mutate(c)
		m := load(t, &fakeProvider{change: c}, 80, 20)
		if !strings.Contains(strings.SplitN(plain(m), "\n", 2)[0], tc.want) {
			t.Errorf("header missing %q", tc.want)
		}
	}
}
func (f *fakeProvider) GetDiff(context.Context, forge.ChangeRef) ([]diff.File, error) {
	return nil, nil
}

func TestChecksShowOnlyFailuresByDefault(t *testing.T) {
	p := &fakeProvider{change: sampleChange(), checks: []forge.Check{
		{Name: "build", Status: forge.CheckSuccess},
		{Name: "unit", Status: forge.CheckSuccess},
		{Name: "docs", Status: forge.CheckSkipped},
		{Name: "e2e", Status: forge.CheckFailure, Description: "timeout"},
	}}
	m := load(t, p, 100, 60)
	out := plain(m)
	if !strings.Contains(out, "2 passed, 1 skipped, 1 failed") {
		t.Errorf("summary missing:\n%s", out)
	}
	if !strings.Contains(out, "e2e") || !strings.Contains(out, "timeout") {
		t.Error("failed checks should be listed")
	}
	if strings.Contains(out, "build") || strings.Contains(out, "docs") {
		t.Error("passing/skipped checks should be hidden by default")
	}

	m, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	out = plain(m)
	if !strings.Contains(out, "build") || !strings.Contains(out, "docs") {
		t.Error("c should list every check")
	}
	if strings.Index(out, "e2e") > strings.Index(out, "build") {
		t.Error("failures should be listed first")
	}
}

func TestChecksAllPassingShowsSummaryOnly(t *testing.T) {
	p := &fakeProvider{change: sampleChange(), checks: []forge.Check{
		{Name: "build", Status: forge.CheckSuccess},
		{Name: "lint", Status: forge.CheckSuccess},
	}}
	out := plain(load(t, p, 100, 60))
	if !strings.Contains(out, "2 passed") || strings.Contains(out, "failed") || strings.Contains(out, "build") {
		t.Errorf("view:\n%s", out)
	}
}
func (f *fakeProvider) ListThreads(context.Context, forge.ChangeRef) ([]forge.Thread, error) {
	return f.threads, nil
}

// commentingProvider also lists the conversation.
type commentingProvider struct {
	*fakeProvider
	comments []forge.Comment
	err      error
}

func (c commentingProvider) ListComments(context.Context, forge.ChangeRef) ([]forge.Comment, error) {
	return c.comments, c.err
}

func TestShowsConversationAndInlineThreads(t *testing.T) {
	fp := &fakeProvider{change: sampleChange(), threads: []forge.Thread{
		{Path: "a.go", Line: 12, Comments: []forge.Comment{
			{Author: "carol", Body: "Why retry here?\nmore detail"}, {Author: "alice", Body: "Flaky API"},
		}},
		{Path: "b.go", Line: 0, Resolved: true, Comments: []forge.Comment{{Author: "bob", Body: "typo"}}},
	}}
	p := commentingProvider{fakeProvider: fp, comments: []forge.Comment{
		{Author: "bob", Body: "Looks **good** overall", CreatedAt: t0.Add(-5 * time.Hour)},
		{Author: "carol", Body: "", CreatedAt: t0.Add(-time.Hour), Review: forge.ReviewChangesRequested},
	}}
	m := New(Options{Summary: summary, Provider: p, Now: func() time.Time { return t0 }, Width: 100, Height: 80, Dark: true})
	m = drive(m, m.Init())
	out := plain(m)
	for _, want := range []string{
		"Conversation (2)", "@bob · 5h ago", "Looks good overall", "@carol · 1h ago · ✗ changes requested",
		"Inline comments (2, 1 unresolved)",
		"● a.go:12  @carol Why retry here? · 1 reply",
		"✓ b.go  @bob typo · outdated · resolved",
		"d opens the diff",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "more detail") {
		t.Error("thread overview should show only the first line")
	}

	// m jumps to the comments.
	small := New(Options{Summary: summary, Provider: p, Now: func() time.Time { return t0 }, Width: 100, Height: 12, Dark: true})
	small = drive(small, small.Init())
	small, _ = small.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if got := plain(small); !strings.Contains(got, "Conversation (2)") {
		t.Errorf("m should scroll to the comments:\n%s", got)
	}

	p.err = errors.New("HTTP 500")
	errView := New(Options{Summary: summary, Provider: p, Now: func() time.Time { return t0 }, Width: 100, Height: 80})
	if got := plain(drive(errView, errView.Init())); !strings.Contains(got, "Could not load comments: HTTP 500") {
		t.Errorf("error not shown:\n%s", got)
	}
}

func TestChrome(t *testing.T) {
	m := load(t, &fakeProvider{change: sampleChange()}, 100, 40)
	lines := strings.Split(plain(m), "\n")
	if !strings.HasPrefix(lines[0], " breview ") || !strings.HasSuffix(strings.TrimRight(lines[0], " "), " open") {
		t.Errorf("title bar = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "────") || !strings.HasPrefix(lines[len(lines)-2], "────") {
		t.Errorf("want rules under the title and over the footer:\n%s", plain(m))
	}
	if !strings.Contains(plain(m), "Reviewers ────") {
		t.Errorf("section headings should carry a rule:\n%s", plain(m))
	}
	for _, l := range strings.Split(m.View(), "\n") {
		if w := ansi.StringWidth(l); w > 100 {
			t.Errorf("line %d wide: %q", w, ansi.Strip(l))
		}
	}
}
