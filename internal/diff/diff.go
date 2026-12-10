// Package diff parses unified diffs into files, hunks and lines.
//
// Two inputs are supported: a full `git diff` (Gitea's .diff endpoint, and
// later local clones) and per-file hunk text (GitHub's and GitLab's file
// lists, which return only the "@@ ..." part of each file).
package diff

import (
	"fmt"
	"strconv"
	"strings"
)

// LineKind classifies a diff line.
type LineKind int

// Line kinds.
const (
	Context LineKind = iota
	Add
	Del
)

// Line is one line of a hunk. Old and New are 1-based line numbers in the
// old and new file; 0 when the line doesn't exist on that side.
type Line struct {
	Kind LineKind
	Old  int
	New  int
	Text string
	// NoNewline marks the last line of a file with no trailing newline.
	NoNewline bool
}

// Hunk is one "@@ -a,b +c,d @@" section.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	// Section is the text after the closing @@ (often the enclosing function).
	Section string
	Lines   []Line
}

// Status is how a file changed.
type Status string

// File statuses.
const (
	Modified Status = "modified"
	Added    Status = "added"
	Deleted  Status = "deleted"
	Renamed  Status = "renamed"
)

// File is one file's changes.
type File struct {
	OldPath string
	NewPath string
	Status  Status
	Binary  bool
	// Unavailable means the forge omitted this file's patch (too large, or
	// collapsed by the server). Hunks is empty.
	Unavailable bool
	Hunks       []Hunk
	Additions   int
	Deletions   int
}

// Path is the file's current path (the old path for deletions).
func (f File) Path() string {
	if f.Status == Deleted || f.NewPath == "" {
		return f.OldPath
	}
	return f.NewPath
}

// CountLines recomputes Additions and Deletions from the hunks.
func (f *File) CountLines() {
	f.Additions, f.Deletions = 0, 0
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case Add:
				f.Additions++
			case Del:
				f.Deletions++
			}
		}
	}
}

// ParseHunks parses per-file patch text made of one or more hunks.
func ParseHunks(patch string) ([]Hunk, error) {
	var hunks []Hunk
	var cur *Hunk
	oldN, newN := 0, 0
	for _, raw := range splitLines(patch) {
		switch {
		case strings.HasPrefix(raw, "@@"):
			h, err := parseHunkHeader(raw)
			if err != nil {
				return nil, err
			}
			hunks = append(hunks, h)
			cur = &hunks[len(hunks)-1]
			oldN, newN = h.OldStart, h.NewStart
		case cur == nil:
			// Ignore anything before the first hunk (e.g. stray headers).
		case strings.HasPrefix(raw, `\`):
			if n := len(cur.Lines); n > 0 {
				cur.Lines[n-1].NoNewline = true
			}
		case strings.HasPrefix(raw, "+"):
			cur.Lines = append(cur.Lines, Line{Kind: Add, New: newN, Text: raw[1:]})
			newN++
		case strings.HasPrefix(raw, "-"):
			cur.Lines = append(cur.Lines, Line{Kind: Del, Old: oldN, Text: raw[1:]})
			oldN++
		default:
			// Context lines start with a space; tolerate a missing one on
			// empty lines, which some tools strip.
			text := strings.TrimPrefix(raw, " ")
			cur.Lines = append(cur.Lines, Line{Kind: Context, Old: oldN, New: newN, Text: text})
			oldN++
			newN++
		}
	}
	return hunks, nil
}

// parseHunkHeader parses "@@ -a,b +c,d @@ section".
func parseHunkHeader(s string) (Hunk, error) {
	rest, ok := strings.CutPrefix(s, "@@ ")
	if !ok {
		return Hunk{}, fmt.Errorf("bad hunk header %q", s)
	}
	ranges, section, ok := strings.Cut(rest, " @@")
	if !ok {
		return Hunk{}, fmt.Errorf("bad hunk header %q", s)
	}
	oldR, newR, ok := strings.Cut(ranges, " ")
	if !ok || !strings.HasPrefix(oldR, "-") || !strings.HasPrefix(newR, "+") {
		return Hunk{}, fmt.Errorf("bad hunk header %q", s)
	}
	var h Hunk
	var err error
	if h.OldStart, h.OldLines, err = parseRange(oldR[1:]); err != nil {
		return Hunk{}, fmt.Errorf("bad hunk header %q: %w", s, err)
	}
	if h.NewStart, h.NewLines, err = parseRange(newR[1:]); err != nil {
		return Hunk{}, fmt.Errorf("bad hunk header %q: %w", s, err)
	}
	h.Section = strings.TrimSpace(section)
	return h, nil
}

func parseRange(s string) (start, count int, err error) {
	a, b, hasCount := strings.Cut(s, ",")
	if start, err = strconv.Atoi(a); err != nil {
		return 0, 0, err
	}
	count = 1
	if hasCount {
		if count, err = strconv.Atoi(b); err != nil {
			return 0, 0, err
		}
	}
	return start, count, nil
}

// ParseGitDiff parses the output of `git diff` (with "diff --git" headers).
func ParseGitDiff(text string) ([]File, error) {
	var files []File
	lines := splitLines(text)
	for i := 0; i < len(lines); {
		if !strings.HasPrefix(lines[i], "diff --git ") {
			i++
			continue
		}
		f := File{Status: Modified}
		f.OldPath, f.NewPath = pathsFromDiffGit(lines[i])
		i++
		// Extended headers until the first hunk or the next file.
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@") && !strings.HasPrefix(lines[i], "diff --git ") {
			l := lines[i]
			switch {
			case strings.HasPrefix(l, "new file mode"):
				f.Status = Added
			case strings.HasPrefix(l, "deleted file mode"):
				f.Status = Deleted
			case strings.HasPrefix(l, "rename from "):
				f.OldPath, f.Status = strings.TrimPrefix(l, "rename from "), Renamed
			case strings.HasPrefix(l, "rename to "):
				f.NewPath, f.Status = strings.TrimPrefix(l, "rename to "), Renamed
			case strings.HasPrefix(l, "Binary files ") || l == "GIT binary patch":
				f.Binary = true
			case strings.HasPrefix(l, "--- "):
				if p := stripPrefix(strings.TrimPrefix(l, "--- ")); p != "" {
					f.OldPath = p
				}
			case strings.HasPrefix(l, "+++ "):
				if p := stripPrefix(strings.TrimPrefix(l, "+++ ")); p != "" {
					f.NewPath = p
				}
			}
			i++
		}
		start := i
		for i < len(lines) && !strings.HasPrefix(lines[i], "diff --git ") {
			i++
		}
		hunks, err := ParseHunks(strings.Join(lines[start:i], "\n"))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path(), err)
		}
		f.Hunks = hunks
		f.CountLines()
		files = append(files, f)
	}
	return files, nil
}

// pathsFromDiffGit extracts paths from "diff --git a/x b/y". It's only a
// fallback: ---/+++ and rename headers are more reliable for odd names.
func pathsFromDiffGit(l string) (string, string) {
	rest := strings.TrimPrefix(l, "diff --git ")
	if i := strings.Index(rest, " b/"); i >= 0 && strings.HasPrefix(rest, "a/") {
		return rest[2:i], rest[i+3:]
	}
	return rest, rest
}

// stripPrefix turns "a/path" or "b/path" into "path" and "/dev/null" into "".
func stripPrefix(p string) string {
	p = strings.TrimSuffix(p, "\t") // git adds a tab before timestamps in some modes
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		p = p[:i]
	}
	if p == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(p, "a/") || strings.HasPrefix(p, "b/") {
		return p[2:]
	}
	return p
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
