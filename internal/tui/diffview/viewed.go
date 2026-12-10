package diffview

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/state"
)

// Viewed marks: `m` toggles a file as viewed. Viewed files collapse, and
// ]f/[f skip them. Marks are stored locally with a fingerprint of the
// file's diff, so a push that changes the file clears its mark. On forges
// that track viewed files themselves (GitHub), marks are synced both ways
// and the forge's state wins when it loads.

type remoteViewedMsg struct {
	seq    uint64
	viewed map[string]bool
	err    error
}

type viewedSyncedMsg struct {
	path string
	err  error
}

func (m Model) syncer() forge.ViewedSyncer {
	s, _ := m.opts.Provider.(forge.ViewedSyncer)
	return s
}

func (m Model) loadRemoteViewed() tea.Cmd {
	s := m.syncer()
	if s == nil {
		return nil
	}
	ref, seq := m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		v, err := s.ViewedFiles(context.Background(), ref)
		return remoteViewedMsg{seq, v, err}
	}
}

// loadLocalViewed marks files whose stored fingerprint still matches.
func (m *Model) loadLocalViewed() {
	m.viewed = make([]bool, len(m.files))
	if m.opts.Viewed == nil {
		return
	}
	marks := m.opts.Viewed.Load(m.opts.Summary.Ref)
	for i, f := range m.files {
		if fp, ok := marks[f.Path()]; ok && fp == state.Fingerprint(f) {
			m.setViewed(i, true)
		}
	}
}

// applyRemoteViewed adopts the forge's viewed state once both it and the
// diff have loaded.
func (m *Model) applyRemoteViewed() {
	if m.remoteViewed == nil || len(m.files) == 0 {
		return
	}
	changed := false
	for i, f := range m.files {
		v, ok := m.remoteViewed[f.Path()]
		if ok && v != m.viewed[i] {
			m.setViewed(i, v)
			changed = true
		}
	}
	if changed {
		m.saveViewed()
		m.rebuildKeepingCursor()
		m.skipReviewed()
	}
}

// skipReviewed moves off a collapsed file onto the next expanded one, so
// the cursor lands on something still to review.
func (m *Model) skipReviewed() {
	if fi := m.currentFile(); fi >= 0 && m.collapsed[fi] {
		m.cursor = m.headerRow(fi)
		m.jumpFile(1)
	}
}

// setViewed updates the mark and the file's collapsed state: viewed files
// collapse; unviewed ones return to their default.
func (m *Model) setViewed(i int, v bool) {
	m.viewed[i] = v
	m.collapsed[i] = v || m.inGroup[i]
}

func (m *Model) saveViewed() {
	if m.opts.Viewed == nil {
		return
	}
	marks := map[string]string{}
	for i, f := range m.files {
		if m.viewed[i] {
			marks[f.Path()] = state.Fingerprint(f)
		}
	}
	if err := m.opts.Viewed.Save(m.opts.Summary.Ref, marks); err != nil {
		m.status = "Could not save viewed files: " + err.Error()
	}
}

// toggleViewed flips the current file's mark. Marking moves on to the next
// file still to review.
func (m *Model) toggleViewed() tea.Cmd {
	fi := m.currentFile()
	if fi < 0 {
		return nil
	}
	v := !m.viewed[fi]
	m.setViewed(fi, v)
	if !v {
		m.collapsed[fi] = false // unmarking means "show me this again"
	}
	m.saveViewed()
	m.rebuild()
	m.cursor = m.headerRow(fi)
	if v {
		m.jumpFile(1)
	}
	m.clamp()

	s := m.syncer()
	if s == nil {
		return nil
	}
	ref, path := m.opts.Summary.Ref, m.files[fi].Path()
	return func() tea.Msg {
		return viewedSyncedMsg{path, s.SetViewed(context.Background(), ref, path, v)}
	}
}

// progress counts viewed files among those outside the collapse group
// (tests, docs, lockfiles), which the header lists separately. A change
// touching only collapse-group files counts all of them.
func (m Model) progress() (viewed, total int) {
	all := true
	for i := range m.files {
		if !m.inGroup[i] {
			all = false
		}
	}
	for i := range m.files {
		if all || !m.inGroup[i] {
			total++
			if m.viewed[i] {
				viewed++
			}
		}
	}
	return viewed, total
}
