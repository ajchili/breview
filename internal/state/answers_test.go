package state

import (
	"testing"

	"github.com/ajchili/breview/internal/forge"
)

func TestAnswersUpdateAndRecover(t *testing.T) {
	s := &Answers{Dir: t.TempDir()}
	ref := forge.ChangeRef{Account: "gh", Repo: "o/r", Number: 3}
	other := forge.ChangeRef{Account: "gl", Repo: "g/sub/p", Number: 9}
	if got := s.Load(ref); len(got) != 0 {
		t.Fatalf("empty store = %+v", got)
	}
	add := func(r forge.ChangeRef, a Answer) {
		t.Helper()
		if err := s.Update(r, func(as []Answer) []Answer { return append(as, a) }); err != nil {
			t.Fatal(err)
		}
	}
	add(ref, Answer{ID: "1", Text: "done"})
	add(ref, Answer{ID: "2", Pending: true})
	add(other, Answer{ID: "3", Pending: true})

	if err := s.RecoverAll(); err != nil {
		t.Fatal(err)
	}
	for _, r := range []forge.ChangeRef{ref, other} {
		for _, a := range s.Load(r) {
			if a.Pending || (a.ID != "1" && a.Error == "") {
				t.Errorf("%s not recovered: %+v", r, a)
			}
		}
	}
	if got := s.Load(ref); got[0].Error != "" || got[0].Text != "done" {
		t.Errorf("finished answer changed: %+v", got[0])
	}

	// Removing every answer removes the file.
	if err := s.Update(ref, func([]Answer) []Answer { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := s.Load(ref); len(got) != 0 {
		t.Errorf("after clearing = %+v", got)
	}
}
