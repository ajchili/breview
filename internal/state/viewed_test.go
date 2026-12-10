package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ajchili/breview/internal/diff"
	"github.com/ajchili/breview/internal/forge"
)

func file(patch string) diff.File {
	f := diff.File{OldPath: "a.go", NewPath: "a.go", Status: diff.Modified}
	f.Hunks, _ = diff.ParseHunks(patch)
	return f
}

func TestViewedRoundTrip(t *testing.T) {
	v := &Viewed{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "work", Repo: "group/sub/proj", Number: 12}
	if got := v.Load(ref); len(got) != 0 {
		t.Fatal("empty store should load nothing")
	}
	if err := v.Save(ref, map[string]string{"a.go": "f1"}); err != nil {
		t.Fatal(err)
	}
	if got := v.Load(ref); got["a.go"] != "f1" {
		t.Fatalf("got %v", got)
	}
	// Different change → separate state.
	if got := v.Load(forge.ChangeRef{Account: "work", Repo: "group/sub/proj", Number: 13}); len(got) != 0 {
		t.Error("state leaked across changes")
	}
	if err := v.Save(ref, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.path(ref)); !os.IsNotExist(err) {
		t.Error("empty marks should delete the file")
	}
}

func TestViewedPathStaysInRoot(t *testing.T) {
	root := t.TempDir()
	v := &Viewed{Dir: root}
	p := v.path(forge.ChangeRef{Account: "../evil", Repo: "../../etc", Number: 1})
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || len(rel) >= 2 && rel[:2] == ".." {
		t.Errorf("path escaped root: %s", p)
	}
}

func TestFingerprintChangesWithContent(t *testing.T) {
	a := Fingerprint(file("@@ -1 +1 @@\n-x\n+y\n"))
	if a != Fingerprint(file("@@ -1 +1 @@\n-x\n+y\n")) {
		t.Error("same diff should fingerprint the same")
	}
	if a == Fingerprint(file("@@ -1 +1 @@\n-x\n+z\n")) {
		t.Error("changed diff should fingerprint differently")
	}
}
