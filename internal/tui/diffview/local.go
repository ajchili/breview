package diffview

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

// Local git fallback: when the forge's API leaves files without a diff
// (too large) or fails to return the diff at all, the change is fetched
// into a cached clone and diffed with git. The results replace the
// missing files in place, so the cursor and viewed marks stay put.

// LocalDiffer computes a change's diff with git (localdiff.Cache).
type LocalDiffer interface {
	Diff(ctx context.Context, ref forge.ChangeRef, src forge.CloneSource) ([]diff.File, error)
}

type localMsg struct {
	seq   uint64
	files []diff.File
	err   error
}

// needsLocal reports whether the API result calls for the git fallback.
func (m Model) needsLocal() bool {
	if m.opts.Local == nil {
		return false
	}
	if _, ok := m.opts.Provider.(forge.Cloner); !ok {
		return false
	}
	if m.err != nil {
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
		files, err := local.Diff(ctx, ref, src)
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
	replaced := 0
	for i, f := range m.files {
		if !f.Unavailable {
			continue
		}
		if lf, ok := byPath[f.Path()]; ok {
			m.files[i] = lf
			replaced++
		}
	}
	if replaced == 0 {
		m.localErr = errors.New("the files were not in the local diff")
	}
	m.hlCache = map[[3]int]string{}
	m.indexThreads()
	m.rebuildKeepingCursor()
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
