package main

import "testing"

func TestReviewLanes(t *testing.T) {
	for _, tc := range []struct {
		height       int
		favorite     bool
		reason, want string
	}{
		{0, true, "", "metadata"},
		{480, true, "", "replace"},
		{480, false, "", "below"},
		{720, false, "", "metadata"},
		{1080, true, "", "priority"},
		{1080, false, "", "normal"},
		{1080, true, missingReference, "source"},
		{1080, true, belowQualityFloor, "replace"},
		{1080, true, "conflict", "check"},
	} {
		q := queueItem{queueInput: queueInput{Height: tc.height}}
		q.assess()
		var v *shortlistVersion
		if tc.reason != "" {
			v = &shortlistVersion{Blocked: true, Reason: tc.reason}
		}
		if got := reviewLane(q, v, candidateFeatures{Plot: "fixture"}, tc.favorite); got != tc.want {
			t.Errorf("%+v got %s", tc, got)
		}
	}
	q := queueItem{queueInput: queueInput{Height: 1080}}
	q.assess()
	if reviewLane(q, nil, candidateFeatures{}, false) != "metadata" {
		t.Error("missing evidence")
	}
	q.Height = 720
	q.Qualified = true
	q.assess()
	if reviewLane(q, nil, candidateFeatures{}, false) != "priority" {
		t.Error("qualified exception")
	}
}
