package diffview

import (
	"strings"
	"testing"
)

func TestBlankRowsAroundOpenFiles(t *testing.T) {
	m := load(t, sampleFiles(), nil, 140, 60)
	m = press(m, "t") // no file tree, so blank rows are blank lines
	lines := strings.Split(plain(m), "\n")
	header := func(name string) int {
		for i, l := range lines {
			if strings.Contains(l, "▾ "+name) || strings.Contains(l, "▸ "+name) {
				return i
			}
		}
		t.Fatalf("no header for %s:\n%s", name, plain(m))
		return -1
	}
	// Between two open files, one blank line.
	if i := header("cmd/main.go"); strings.TrimSpace(lines[i-1]) != "" || strings.TrimSpace(lines[i-2]) == "" {
		t.Errorf("want exactly one blank line above cmd/main.go:\n%s", plain(m))
	}
	// After the last open file, a blank line before the collapsed group,
	// whose headers stay together.
	readme, test := header("README.md"), header("internal/cli/auth_test.go")
	if strings.TrimSpace(lines[readme-1]) != "" {
		t.Errorf("want a blank line above the collapsed group:\n%s", plain(m))
	}
	if test != readme+1 {
		t.Errorf("collapsed files should stay adjacent:\n%s", plain(m))
	}
	// The cursor never lands on a blank row, either way.
	for range len(m.rows) {
		if m.rows[m.cursor].kind == rowBlank {
			t.Fatalf("cursor on blank row %d going down", m.cursor)
		}
		m = press(m, "j")
	}
	for range len(m.rows) {
		if m.rows[m.cursor].kind == rowBlank {
			t.Fatalf("cursor on blank row %d going up", m.cursor)
		}
		m = press(m, "k")
	}
	if m.cursor != 0 {
		t.Errorf("k to the top → row %d", m.cursor)
	}
}
