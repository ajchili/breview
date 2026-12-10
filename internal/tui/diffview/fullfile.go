package diffview

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/localdiff"
)

// E shows the current file in full: the forge's patch only carries a few
// lines around each change, so the file is diffed again with git (in the
// cached clone) with unlimited context. E again goes back to the patch.

type fullMsg struct {
	seq   uint64
	file  int
	path  string
	files []diff.File
	err   error
}

func (m *Model) toggleFull() tea.Cmd {
	fi := m.currentFile()
	if fi < 0 {
		return nil
	}
	if orig, ok := m.full[fi]; ok {
		delete(m.full, fi)
		m.replaceFile(fi, orig)
		m.status = ""
		return nil
	}
	if m.fullLoading[fi] {
		return nil
	}
	f := m.files[fi]
	cl, ok := m.opts.Provider.(forge.Cloner)
	switch {
	case f.Binary:
		m.status = "Binary file: nothing more to show"
		return nil
	case m.opts.Local == nil || !ok:
		m.status = "The whole file needs git on PATH and a forge breview can clone from"
		return nil
	}
	var paths []string
	for _, p := range []string{f.OldPath, f.NewPath} {
		if p != "" && (len(paths) == 0 || paths[0] != p) {
			paths = append(paths, p)
		}
	}
	if m.fullLoading == nil {
		m.fullLoading = map[int]bool{}
	}
	m.fullLoading[fi] = true
	m.status = "Loading " + f.Path() + " with git…"
	local, ref, seq, path := m.opts.Local, m.opts.Summary.Ref, m.seq, f.Path()
	return func() tea.Msg {
		ctx := context.Background()
		src, err := cl.CloneSource(ctx, ref)
		if err != nil {
			return fullMsg{seq: seq, file: fi, path: path, err: err}
		}
		files, err := local.Diff(ctx, ref, src, localdiff.Options{Paths: paths, Context: localdiff.FullFile})
		return fullMsg{seq, fi, path, files, err}
	}
}

func (m *Model) applyFull(msg fullMsg) {
	delete(m.fullLoading, msg.file)
	if msg.file >= len(m.files) || m.files[msg.file].Path() != msg.path {
		return
	}
	if msg.err != nil {
		m.status = "Could not load the whole file: " + msg.err.Error()
		return
	}
	for _, f := range msg.files {
		if f.Path() != msg.path {
			continue
		}
		if len(f.Hunks) == 0 {
			break
		}
		if m.full == nil {
			m.full = map[int]diff.File{}
		}
		m.full[msg.file] = m.files[msg.file]
		m.replaceFile(msg.file, f)
		m.status = "Whole file · E for the diff"
		return
	}
	m.status = "git has no diff for " + msg.path + " (has the change moved on? reopen it)"
}

// replaceFile swaps a file's diff, keeping the cursor on the same line.
func (m *Model) replaceFile(fi int, f diff.File) {
	var want []diff.Line
	if m.cursor < len(m.rows) {
		for _, li := range rowLines(m.rows[m.cursor]) {
			r := m.rows[m.cursor]
			want = append(want, m.files[r.file].Hunks[r.hunk].Lines[li])
		}
	}
	m.files[fi] = f
	m.collapsed[fi] = false
	m.hlCache = map[[3]int]string{}
	m.rebuildKeepingCursor()
	if len(want) == 0 {
		return
	}
	for i, r := range m.rows {
		if r.file != fi {
			continue
		}
		for _, li := range rowLines(r) {
			l := m.files[fi].Hunks[r.hunk].Lines[li]
			for _, w := range want {
				if l.Kind == w.Kind && l.Old == w.Old && l.New == w.New {
					m.cursor = i
					m.clamp()
					return
				}
			}
		}
	}
}
