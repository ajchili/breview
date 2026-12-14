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

func TestMarkOutdatedAndOwnReview(t *testing.T) {
	rs := MergeReviewers([]string{"carol"}, nil, []ReviewEvent{
		{User: "me", State: ReviewApproved, Commit: "old"},
		{User: "bob", State: ReviewApproved, Commit: "head"},
		{User: "dan", State: ReviewCommented}, // no commit reported
		{User: "carol", State: ReviewApproved, Commit: "old"},
	})
	MarkOutdated(rs, "head")
	got := map[string]bool{}
	for _, r := range rs {
		got[r.Name] = r.Outdated
	}
	// carol was asked again, so she's pending, not outdated.
	if !got["me"] || got["bob"] || got["dan"] || got["carol"] {
		t.Errorf("outdated = %v", got)
	}
	if r := OwnReviewOf(rs, "me"); r != (OwnReview{State: ReviewApproved, Outdated: true}) {
		t.Errorf("me = %+v", r)
	}
	if r := OwnReviewOf(append(rs, Reviewer{Name: "zed", Team: true, State: ReviewApproved}), "zed"); r.State != ReviewPending {
		t.Errorf("unlisted user / team = %+v", r)
	}
}

func TestMergeLists(t *testing.T) {
	at := func(n int64, h int) ChangeSummary {
		return ChangeSummary{Ref: ChangeRef{Repo: "o/r", Number: n}, UpdatedAt: time.Date(2026, 1, 1, h, 0, 0, 0, time.UTC)}
	}
	got := MergeLists([]ChangeSummary{at(1, 1), at(2, 2)}, []ChangeSummary{at(2, 2), at(3, 3)})
	if len(got) != 3 || got[0].Ref.Number != 3 || got[1].Ref.Number != 2 || got[2].Ref.Number != 1 {
		t.Errorf("got %+v", got)
	}
}
