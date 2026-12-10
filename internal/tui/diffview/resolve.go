package diffview

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/forge"
)

// `x` resolves or unresolves the thread under the cursor. It's applied on
// the forge right away (resolving is a state change, not review content);
// the thread updates once the forge confirms.

type resolvedMsg struct {
	seq      uint64
	threadID string
	resolved bool
	err      error
}

func (m *Model) toggleResolved() tea.Cmd {
	if m.cursor >= len(m.rows) || m.rows[m.cursor].kind != rowThread {
		m.status = "x resolves the comment thread under the cursor"
		return nil
	}
	r, ok := m.opts.Provider.(forge.ThreadResolver)
	if !ok {
		m.status = "Resolving threads isn't supported for this forge"
		return nil
	}
	t := m.threads[m.rows[m.cursor].thread]
	want := !t.Resolved
	if want {
		m.status = "Resolving…"
	} else {
		m.status = "Unresolving…"
	}
	ref, seq := m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		err := r.SetResolved(context.Background(), ref, t, want)
		return resolvedMsg{seq, t.ID, want, err}
	}
}

func (m *Model) applyResolved(msg resolvedMsg) {
	if msg.err != nil {
		m.status = "Could not update the thread: " + msg.err.Error()
		return
	}
	for i := range m.threads {
		if m.threads[i].ID == msg.threadID {
			m.threads[i].Resolved = msg.resolved
			m.expanded[i] = !msg.resolved // resolved threads fold, like on load
		}
	}
	if msg.resolved {
		m.status = "Thread resolved"
	} else {
		m.status = "Thread unresolved"
	}
	m.rebuildKeepingCursor()
	for i, r := range m.rows { // land on the thread's first row
		if r.kind == rowThread && m.threads[r.thread].ID == msg.threadID {
			m.cursor = i
			break
		}
	}
	m.clamp()
}
