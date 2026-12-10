package forge

import (
	"testing"
	"time"
)

func TestMergeReviewers(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 0, m, 0, 0, time.UTC) }
	got := MergeReviewers(
		[]string{"pend", "rereq"},
		[]string{"core"},
		[]ReviewEvent{
			{User: "rereq", State: ReviewApproved, At: at(1)},        // re-requested → pending
			{User: "appr", State: ReviewApproved, At: at(2)},         // approved…
			{User: "appr", State: ReviewCommented, At: at(3)},        // …a later comment doesn't undo it
			{User: "flip", State: ReviewChangesRequested, At: at(1)}, //
			{User: "flip", State: ReviewApproved, At: at(4)},         // latest decisive wins
			{User: "talk", State: ReviewCommented, At: at(5)},        // comment only
			{User: "gone", State: ReviewApproved, At: at(1)},         //
			{User: "gone", State: ReviewDismissed, At: at(6)},        // dismissed
			{User: "", State: ReviewApproved, At: at(1)},             // ghost user ignored
		},
	)
	want := []struct {
		name  string
		team  bool
		state ReviewState
	}{
		{"pend", false, ReviewPending},
		{"rereq", false, ReviewPending},
		{"core", true, ReviewPending},
		{"appr", false, ReviewApproved},
		{"flip", false, ReviewApproved},
		{"talk", false, ReviewCommented},
		{"gone", false, ReviewDismissed},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d reviewers: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Name != w.name || got[i].Team != w.team || got[i].State != w.state {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestCheckCounts(t *testing.T) {
	n := CheckCounts([]Check{{Status: CheckSuccess}, {Status: CheckSuccess}, {Status: CheckFailure}})
	if n[CheckSuccess] != 2 || n[CheckFailure] != 1 || n[CheckPending] != 0 {
		t.Errorf("counts = %v", n)
	}
}
