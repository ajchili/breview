// Package highlight syntax-highlights single lines of code for the diff view.
//
// Lines are tokenised one at a time, so constructs spanning lines (block
// comments, multi-line strings) may be colored imperfectly. That keeps it
// cheap and works on hunks, which rarely contain whole constructs anyway.
package highlight

import (
	"image/color"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// Highlighter renders code with a light or dark color scheme.
type Highlighter struct {
	style *chroma.Style

	mu     sync.Mutex
	cache  map[chroma.TokenType]lipgloss.Style
	lexers map[string]chroma.Lexer
}

// New returns a highlighter using GitHub's dark or light colors.
func New(dark bool) *Highlighter { return NewStyle("", dark) }

// StyleExists reports whether name is a known Chroma style.
func StyleExists(name string) bool {
	_, ok := styles.Registry[name]
	return ok
}

// NewStyle returns a highlighter using the named Chroma style, or GitHub's
// dark or light colors when name is empty or unknown.
func NewStyle(name string, dark bool) *Highlighter {
	if !StyleExists(name) {
		name = "github"
		if dark {
			name = "github-dark"
		}
	}
	return &Highlighter{
		style:  styles.Get(name),
		cache:  map[chroma.TokenType]lipgloss.Style{},
		lexers: map[string]chroma.Lexer{},
	}
}

// lexer returns the lexer for a file path, or nil for unknown file types.
func (h *Highlighter) lexer(path string) chroma.Lexer {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, ok := h.lexers[path]
	if !ok {
		if l = lexers.Match(path); l != nil {
			l = chroma.Coalesce(l)
		}
		h.lexers[path] = l
	}
	return l
}

func (h *Highlighter) tokenStyle(t chroma.TokenType) lipgloss.Style {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.cache[t]; ok {
		return s
	}
	e := h.style.Get(t)
	s := lipgloss.NewStyle()
	if e.Colour.IsSet() {
		s = s.Foreground(lipgloss.Color(e.Colour.String()))
	}
	if e.Bold == chroma.Yes {
		s = s.Bold(true)
	}
	if e.Italic == chroma.Yes {
		s = s.Italic(true)
	}
	h.cache[t] = s
	return s
}

// Line highlights one line of code from the file at path. bg, if non-nil,
// is applied behind every token (used for added/removed lines). Unknown
// file types are returned with only the background applied.
func (h *Highlighter) Line(path, text string, bg color.Color) string {
	withBG := func(s lipgloss.Style) lipgloss.Style {
		if bg != nil {
			return s.Background(bg)
		}
		return s
	}
	l := h.lexer(path)
	if l == nil {
		return withBG(lipgloss.NewStyle()).Render(text)
	}
	it, err := l.Tokenise(nil, text)
	if err != nil {
		return withBG(lipgloss.NewStyle()).Render(text)
	}
	var b strings.Builder
	for tok := it(); tok != chroma.EOF; tok = it() {
		v := strings.TrimRight(tok.Value, "\n") // lexers may append a newline
		if v == "" {
			continue
		}
		b.WriteString(withBG(h.tokenStyle(tok.Type)).Render(v))
	}
	return b.String()
}
