package state

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ajchili/breview/internal/forge"
)

func TestDraftsRoundTrip(t *testing.T) {
	d := &Drafts{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}
	p, err := d.Load(ref)
	if err != nil || !p.Empty() {
		t.Fatalf("fresh = %+v, %v", p, err)
	}
	p = Pending{HeadSHA: "abc", Drafts: []forge.Draft{{
		ID: NewID(), Kind: forge.DraftInline, Body: "nit",
		Position:  &forge.Position{Path: "a.go", Side: forge.SideNew, Line: 3},
		CreatedAt: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	}}}
	if err := d.Save(ref, p); err != nil {
		t.Fatal(err)
	}
	got, err := d.Load(ref)
	if err != nil || len(got.Drafts) != 1 || got.Drafts[0].Position.Line != 3 || got.HeadSHA != "abc" {
		t.Fatalf("got = %+v, %v", got, err)
	}
	info, err := os.Stat(refPath(d.Dir, ref))
	if err != nil || (info.Mode().Perm() != 0o600 && runtime.GOOS != "windows") { // Windows has no Unix modes
		t.Errorf("perm = %v, %v", info.Mode().Perm(), err)
	}
	// Emptying removes the file.
	if err := d.Save(ref, Pending{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(refPath(d.Dir, ref)); !os.IsNotExist(err) {
		t.Error("empty pending review should remove the file")
	}
}

func TestDraftsCorruptIsError(t *testing.T) {
	d := &Drafts{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 7}
	if err := writeJSON(refPath(d.Dir, ref), "x", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(refPath(d.Dir, ref), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Load(ref); err == nil {
		t.Error("corrupt drafts must not load as empty")
	}
}
