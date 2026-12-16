package diffview

import (
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

// Markdown in thread boxes: agent answers and comment bodies are usually
// markdown, so they're rendered (headings, lists, code blocks…) rather than
// shown raw. Rendered lines carry ANSI styling; use ansi.Strip where the
// plain text is needed (search, the cursor row).

type mdKey struct {
	text string
	w    int
}

// markdownLines renders text as markdown wrapped to w cells, one string per
// line. It falls back to plain wrapping if rendering fails.
func (m Model) markdownLines(text string, w int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	key := mdKey{text, w}
	if lines, ok := m.mdCache[key]; ok {
		return lines
	}
	lines := renderMarkdown(text, w, m.opts.Dark)
	if lines == nil {
		lines = wrap(text, w)
	}
	if m.mdCache != nil {
		m.mdCache[key] = lines
	}
	return lines
}

func renderMarkdown(text string, w int, dark bool) []string {
	cfg := styles.LightStyleConfig
	if dark {
		cfg = styles.DarkStyleConfig
	}
	// The thread box draws its own gutter: drop glamour's document margin
	// and the blank lines around the document.
	zero := uint(0)
	cfg.Document.Margin = &zero
	cfg.Document.BlockPrefix = ""
	cfg.Document.BlockSuffix = ""

	r, err := glamour.NewTermRenderer(glamour.WithStyles(cfg), glamour.WithWordWrap(w))
	if err != nil {
		return nil
	}
	out, err := r.Render(text)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		lines[i] = trimRightANSI(l)
	}
	// Collapse runs of blank lines and trim blank edges.
	var res []string
	for _, l := range lines {
		blank := strings.TrimSpace(ansi.Strip(l)) == ""
		if blank && (len(res) == 0 || res[len(res)-1] == "") {
			continue
		}
		if blank {
			l = ""
		}
		res = append(res, l)
	}
	for len(res) > 0 && res[len(res)-1] == "" {
		res = res[:len(res)-1]
	}
	return res
}

// trimRightANSI drops glamour's trailing padding so a line is no wider than
// its text, keeping the styling of what remains.
func trimRightANSI(l string) string {
	n := ansi.StringWidth(strings.TrimRight(ansi.Strip(l), " "))
	if n == ansi.StringWidth(l) {
		return l
	}
	return ansi.Truncate(l, n, "") + "\x1b[0m"
}
