package diffview

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
	"github.com/ajchili/breview/internal/localdiff"
)

// Local git fallback: when the forge's API leaves files without a diff
// (too large), returns fewer files than the change has (GitHub stops
// listing at 3000), or fails to return the diff at all, the change is
// fetched into a cached clone and diffed with git. The results fill in
// the missing files, keeping the cursor and viewed marks where they are.

// LocalDiffer computes a change's diff with git (localdiff.Cache).
type LocalDiffer interface {
	Diff(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource, opts localdiff.Options) ([]diff.File, error)
}

type localMsg struct {
	seq   uint64
	files []diff.File
	err   error
}

// truncated reports whether the forge listed fewer files than the change
// has.
func (m Model) truncated() bool {
	c := m.opts.Change
	return c != nil && len(m.files) > 0 && c.ChangedFiles > len(m.files)
}

// needsLocal reports whether the API result calls for the git fallback.
func (m Model) needsLocal() bool {
	if m.opts.Local == nil {
		return false
	}
	if _, ok := m.opts.Provider.(forge.Cloner); !ok {
		return false
	}
	if m.err != nil || m.truncated() {
		return true
	}
	for _, f := range m.files {
		if f.Unavailable {
			return true
		}
	}
	return false
}

func (m *Model) startLocal() tea.Cmd {
	m.localLoading = true
	m.rebuildKeepingCursor() // notes on unavailable files show progress
	cl := m.opts.Provider.(forge.Cloner)
	local, ref, seq := m.opts.Local, m.opts.Summary.Ref, m.seq
	return func() tea.Msg {
		ctx := context.Background()
		src, err := cl.CloneSource(ctx, ref)
		if err != nil {
			return localMsg{seq: seq, err: err}
		}
		files, err := local.Diff(ctx, ref, src, localdiff.Options{})
		return localMsg{seq, files, err}
	}
}

func (m *Model) applyLocal(msg localMsg) {
	m.localLoading = false
	if msg.err != nil {
		m.localErr = msg.err
		if m.err != nil {
			m.err = fmt.Errorf("%w; local git fallback: %w", m.err, msg.err)
		} else {
			m.status = "Local git diff failed: " + msg.err.Error()
		}
		m.rebuildKeepingCursor()
		return
	}
	if m.err != nil {
		// The API gave nothing: the local diff is the whole change.
		m.err = nil
		m.setFiles(msg.files)
		m.applyRemoteViewed()
		return
	}
	byPath := map[string]diff.File{}
	for _, f := range msg.files {
		byPath[f.Path()] = f
	}
	have := map[string]bool{}
	replaced, unavailable := 0, 0
	for i, f := range m.files {
		have[f.Path()] = true
		if !f.Unavailable {
			continue
		}
		unavailable++
		if lf, ok := byPath[f.Path()]; ok {
			m.files[i] = lf
			replaced++
		}
	}
	// Files the forge didn't list at all go after the others, in git's
	// order.
	var added []diff.File
	for _, f := range msg.files {
		if !have[f.Path()] {
			added = append(added, f)
		}
	}
	if unavailable > 0 && replaced == 0 {
		m.localErr = errors.New("the files were not in the local diff")
	}
	if len(added) == 0 {
		m.hlCache = map[[3]int]string{}
		m.indexThreads()
		m.rebuildKeepingCursor()
		return
	}
	var cur row
	if m.cursor < len(m.rows) {
		cur = m.rows[m.cursor]
	}
	m.setFiles(append(m.files, added...))
	m.applyRemoteViewed()
	for i, r := range m.rows {
		if sameSpot(cur, r) {
			m.cursor = i
			break
		}
	}
	m.clamp()
	m.status = fmt.Sprintf("Added %d file(s) the forge didn't list, via git", len(added))
}

// unavailableNote explains a file the forge didn't return a diff for.
func (m Model) unavailableNote() string {
	switch {
	case m.localLoading:
		return "Diff not provided by the forge (file too large) · fetching it with git…"
	case m.localErr != nil:
		return "Diff not provided by the forge (file too large) · git fallback failed: " + m.localErr.Error() + " · o to open in browser"
	}
	return "Diff not provided by the forge (file too large) · o to open in browser"
}
