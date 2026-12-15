package diffview

import (
	"fmt"

	"github.com/ajchili/breview/internal/tui/style"
)

// `?` shows every key; the footer keeps to the common ones.

const shortHelp = "q back · j/k move · ]f/[f file · c comment · r reply · S submit · m viewed · a ask agent · / search · ? help"

var helpSections = []struct {
	title string
	keys  [][2]string
}{
	{"Move", [][2]string{
		{"j / k", "line down / up"},
		{"20j / 5k", "20 lines down / 5 up (also :20j, :5k)"},
		{":42", "go to line 42 of the file"},
		{"ctrl+d / ctrl+u", "half page down / up"},
		{"gg / G", "top / bottom"},
		{"]f / [f", "next / previous file (skips collapsed)"},
		{"]h / [h", "next / previous hunk"},
		{"]c / [c", "next / previous comment thread"},
		{"n / N", "next / previous search match, or thread when not searching"},
		{"/", "search paths, lines and comments (esc clears)"},
	}},
	{"Files", [][2]string{
		{"enter / za", "expand or collapse the file (or a thread)"},
		{"zA", "expand or collapse all tests, docs and lockfiles"},
		{"gc", "jump to the collapsed group"},
		{"m", "mark the file viewed / unviewed"},
		{"s", "unified / side-by-side"},
		{"w", "wrap / cut off long lines"},
		{"t", "show / hide the file tree"},
		{"E", "show the whole file / back to the diff (uses git)"},
	}},
	{"Review", [][2]string{
		{"c", "comment on the line or selection"},
		{"v", "select a line range"},
		{"C", "suggest a change for the line or selection"},
		{"r", "reply to the thread"},
		{"x", "resolve / unresolve the thread (applied now)"},
		{"e / D", "edit / delete the draft under the cursor"},
		{"S", "submit the review"},
	}},
	{"Composer", [][2]string{
		{"ctrl+s", "save the draft"},
		{"ctrl+e", "edit in $VISUAL / $EDITOR"},
		{"ctrl+p", "markdown preview"},
		{"esc", "cancel"},
	}},
	{"Other", [][2]string{
		{"a", "ask the agent about the line or selection; it answers inline (on an answer: follow up)"},
		{"A", "open the agent in the terminal (continues the conversation)"},
		{"D", "dismiss the agent answer under the cursor"},
		{"o", "open in browser"},
		{"q / esc", "back"},
	}},
}

func (m Model) renderHelp(rows int) []string {
	out := []string{boldStyle.Render("Keys"), ""}
	for _, s := range helpSections {
		out = append(out, boldStyle.Render(s.title))
		for _, k := range s.keys {
			out = append(out, fmt.Sprintf("  %-18s %s", k[0], style.Dim(k[1])))
		}
		out = append(out, "")
	}
	out = append(out, style.Dim("any key closes"))
	if len(out) > rows { // two columns would be nicer; scrolling is overkill here
		out = out[:rows]
	}
	return out
}
