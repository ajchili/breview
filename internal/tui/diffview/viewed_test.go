package diffview

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/config"
	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

// syncProvider adds GitHub-style viewed sync to fakeProvider.
type syncProvider struct {
	fakeProvider
	remote  map[string]bool
	setErr  error
	setCall []string
}

func (s *syncProvider) ViewedFiles(context.Context, forge.ChangeRef) (map[string]bool, error) {
	return s.remote, nil
}

func (s *syncProvider) SetViewed(_ context.Context, _ forge.ChangeRef, path string, v bool) error {
	mark := "-"
	if v {
		mark = "+"
	}
	s.setCall = append(s.setCall, mark+path)
	return s.setErr
}

var ref7 = forge.ChangeRef{Account: "work", Repo: "o/r", Number: 7}

func loadViewed(t *testing.T, p forge.Provider, store *state.Viewed) Model {
	t.Helper()
	m := New(Options{
		Summary:  forge.ChangeSummary{Ref: ref7, Title: "Add thing"},
		Provider: p,
		Collapse: config.DefaultCollapse,
		Width:    140, Height: 60,
		Viewed: store,
		Now:    func() time.Time { return t0 },
	})
	return run(m, m.Init())
}

// run executes a command tree synchronously, feeding results back in.
func run(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if strings.HasPrefix(fmt.Sprintf("%T", msg), "cursor.") {
		return m // text cursor blinks reschedule forever; tests don't need them
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = run(m, c)
		}
		return m
	}
	m, next := m.Update(msg)
	return run(m, next)
}

func TestMarkViewedPersistsAndAdvances(t *testing.T) {
	store := &state.Viewed{Dir: t.TempDir()}
	m := loadViewed(t, fakeProvider{files: sampleFiles()}, store)
	if currentPath(m) != "internal/cli/auth.go" {
		t.Fatalf("start = %s", currentPath(m))
	}
	m = run(m.Update(key("m")))
	if !m.viewed[1] || !m.collapsed[1] {
		t.Fatal("auth.go should be viewed and collapsed")
	}
	if currentPath(m) != "cmd/main.go" {
		t.Errorf("after m, cursor on %s; want next unreviewed file", currentPath(m))
	}
	v := plain(m)
	for _, want := range []string{"1/4 viewed", "✓ viewed", "m viewed"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q", want)
		}
	}

	// Reopening restores the mark.
	m2 := loadViewed(t, fakeProvider{files: sampleFiles()}, store)
	if !m2.viewed[1] || !m2.collapsed[1] {
		t.Error("mark not restored from disk")
	}

	// A new push changing the file clears it.
	files := sampleFiles()
	files[1] = file("internal/cli/auth.go", diff.Modified, "@@ -1 +1 @@\n-a\n+changed\n")
	m3 := loadViewed(t, fakeProvider{files: files}, store)
	if m3.viewed[1] {
		t.Error("changed file should no longer be viewed")
	}

	// Unmarking expands the file again.
	m2 = press(m2, "g", "g")
	for currentPath(m2) != "internal/cli/auth.go" {
		m2 = press(m2, "j")
	}
	m2 = run(m2.Update(key("m")))
	if m2.viewed[1] || m2.collapsed[1] {
		t.Error("unmarked file should be expanded")
	}
	if got := store.Load(ref7); len(got) != 0 {
		t.Errorf("store = %v", got)
	}
}

func TestRemoteViewedWinsAndSyncs(t *testing.T) {
	store := &state.Viewed{Dir: t.TempDir()}
	files := sampleFiles()
	// Locally viewed, but unviewed on the forge (e.g. unmarked in the browser).
	if err := store.Save(ref7, map[string]string{"cmd/main.go": state.Fingerprint(files[4])}); err != nil {
		t.Fatal(err)
	}
	p := &syncProvider{
		fakeProvider: fakeProvider{files: files},
		remote:       map[string]bool{"internal/cli/auth.go": true, "cmd/main.go": false},
	}
	m := loadViewed(t, p, store)
	if !m.viewed[1] || m.viewed[4] {
		t.Fatalf("viewed = %v", m.viewed)
	}
	if got := store.Load(ref7); len(got) != 1 || got["internal/cli/auth.go"] == "" {
		t.Errorf("store not updated from forge: %v", got)
	}

	m = run(m.Update(key("m"))) // cursor is on cmd/main.go, the first unviewed file
	if strings.Join(p.setCall, ",") != "+cmd/main.go" {
		t.Errorf("SetViewed calls = %v", p.setCall)
	}

	p.setErr = errors.New("forbidden")
	m = press(m, "g", "g")
	m = run(m.Update(key("m")))
	if !strings.Contains(plain(m), "Could not sync viewed state") {
		t.Error("sync error not shown")
	}
}
