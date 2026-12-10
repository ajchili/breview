package diffview

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ajchili/breview/internal/forge"
)

type resolveProvider struct {
	fakeProvider
	calls *[]string
	err   error
}

func (r resolveProvider) SetResolved(_ context.Context, _ forge.ChangeRef, t forge.Thread, resolved bool) error {
	*r.calls = append(*r.calls, t.ID+map[bool]string{true: "+", false: "-"}[resolved])
	return r.err
}

func TestResolveThread(t *testing.T) {
	threads := []forge.Thread{{ID: "t1", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11,
		Comments: []forge.Comment{{Author: "bob", Body: "why?"}, {Author: "me", Body: "fixed"}}}}
	var calls []string
	p := resolveProvider{fakeProvider: fakeProvider{files: sampleFiles(), threads: threads}, calls: &calls}
	m := New(Options{Summary: forge.ChangeSummary{Ref: ref7}, Provider: p, Width: 140, Height: 60, Now: loadDrafts(t, nil, nil).opts.Now})
	m = run(m, m.Init())
	m = press(m, "n")
	m = run(m.Update(key("x")))
	if strings.Join(calls, ",") != "t1+" || !m.threads[0].Resolved || m.expanded[0] {
		t.Fatalf("calls=%v resolved=%v expanded=%v", calls, m.threads[0].Resolved, m.expanded[0])
	}
	v := plain(m)
	if !strings.Contains(v, "Thread resolved") || !strings.Contains(v, "resolved · 2 comments") {
		t.Errorf("view:\n%s", v)
	}
	if m.rows[m.cursor].kind != rowThread {
		t.Error("cursor should stay on the thread")
	}
	// Unresolve.
	m = run(m.Update(key("x")))
	if strings.Join(calls, ",") != "t1+,t1-" || m.threads[0].Resolved || !m.expanded[0] {
		t.Errorf("unresolve: calls=%v", calls)
	}
}

func TestResolveFailureKeepsState(t *testing.T) {
	threads := []forge.Thread{{ID: "t1", Path: "internal/cli/auth.go", Side: forge.SideNew, Line: 11,
		Comments: []forge.Comment{{Author: "bob", Body: "why?"}}}}
	var calls []string
	p := resolveProvider{fakeProvider: fakeProvider{files: sampleFiles(), threads: threads}, calls: &calls, err: errors.New("HTTP 403")}
	m := New(Options{Summary: forge.ChangeSummary{Ref: ref7}, Provider: p, Width: 140, Height: 60})
	m = run(m, m.Init())
	m = press(m, "n")
	m = run(m.Update(key("x")))
	if m.threads[0].Resolved || !strings.Contains(plain(m), "Could not update the thread: HTTP 403") {
		t.Error("failure should leave the thread and explain")
	}
	// Not on a thread / unsupported forge.
	m = press(m, "g", "g")
	m = run(m.Update(key("x")))
	if !strings.Contains(plain(m), "x resolves the comment thread under the cursor") {
		t.Error("x off a thread should explain")
	}
	m2 := load(t, sampleFiles(), nil, 140, 60)
	m2.threads = threads
	m2.indexThreads()
	m2.rebuild()
	m2 = press(m2, "n")
	m2 = run(m2.Update(key("x")))
	if !strings.Contains(plain(m2), "isn't supported for this forge") {
		t.Error("unsupported forge should explain")
	}
}
