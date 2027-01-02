package main

import "testing"

func TestPendingInterestRankingIsolation(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[
 {"code":"A-1","height":1080,"actors":["A","a"],"genres":["Drama"]},
 {"code":"A-2","height":1080,"actors":["a"],"genres":["Drama"]},
 {"code":"A-3","height":1080,"actors":["Other"]},
 {"code":"A-4","height":480,"actors":["Other"]}
 ]`)); err != nil {
		t.Fatal(err)
	}
	rank := func(private bool) []shortlistEntry {
		r, e := rankedShortlist(db, nil, nil, private)
		if e != nil || len(r) != 4 {
			t.Fatalf("ranking %v len=%d", e, len(r))
		}
		return r
	}
	base := rank(true)
	if base[0].Summary.Code != "A-3" || base[0].Interest == nil {
		t.Fatal("baseline")
	}
	if _, err = db.Exec("INSERT INTO candidate_interest(candidate,choice,version) SELECT id, 'want', 1 FROM candidates WHERE code IN ('A-1','A-4')"); err != nil {
		t.Fatal(err)
	}
	got := rank(true)
	if got[0].Summary.Code != "A-1" || got[0].Score != 0 || got[1].Summary.Code != "A-2" || got[1].Score != 0.375 || got[3].Summary.Code != "A-4" || got[3].Suggestion != base[3].Suggestion {
		t.Fatalf("wanted %+v", got)
	}
	for i, r := range rank(false) {
		if r.Interest != nil || r.Score != 0 || r.ID != base[i].ID {
			t.Fatal("interest exposed")
		}
	}
	if _, err = db.Exec("UPDATE candidate_interest SET choice='skip'"); err != nil {
		t.Fatal(err)
	}
	got = rank(true)
	if got[0].Summary.Code != "A-3" || got[1].Score != -0.375 || got[2].Interest.Choice != "skip" {
		t.Fatal("negative")
	}
	if _, err = db.Exec("UPDATE candidate_interest SET choice='',version=2"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rank(true) {
		if r.ID != base[i].ID || r.Score != 0 {
			t.Fatal("undo")
		}
	}
}

func TestPendingInterestMixedSignals(t *testing.T) {
	rows := []shortlistEntry{
		{ID: 1, Summary: &reviewSummary{Actors: []string{"A"}}},
		{ID: 2, Summary: &reviewSummary{Actors: []string{"a"}}},
		{ID: 3, Summary: &reviewSummary{Actors: []string{"a"}}},
		{ID: 4, Summary: &reviewSummary{Genres: []string{"A"}}},
	}
	applyCandidateInterests(rows, map[int64]candidateInterest{1: {Choice: "want"}, 2: {Choice: "skip"}})
	for _, r := range rows {
		if r.Score != 0 || len(r.Why) > 0 {
			t.Fatal("opposing preferences should cancel")
		}
	}
	rows = append(rows, shortlistEntry{ID: 5, Summary: &reviewSummary{Genres: []string{"A", "A"}}})
	applyCandidateInterests(rows, map[int64]candidateInterest{1: {Choice: "want"}, 5: {Choice: "skip"}})
	if rows[2].Score != 0.25 || rows[3].Score != -0.125 {
		t.Fatal("independent features or deduplication failed")
	}
}

func TestInterestScopeAndCommonLabels(t *testing.T) {
	for scope, expected := range map[string]int{"item": 0, "cast": 1, "genre": 2, "": 3} {
		rows := make([]shortlistEntry, 20)
		for i := range rows {
			rows[i].ID = int64(i + 1)
			rows[i].Summary = &reviewSummary{Genres: []string{"common"}}
		}
		for _, i := range []int{0, 1} {
			rows[i].Summary.Actors = []string{"shared"}
		}
		for _, i := range []int{0, 2} {
			rows[i].Summary.Genres = append(rows[i].Summary.Genres, "rare")
		}
		applyCandidateInterests(rows, map[int64]candidateInterest{1: {Choice: "want", Scope: scope}})
		mask := 0
		for i, row := range rows {
			if row.Score != 0 {
				if i == 0 {
					t.Fatal("self")
				}
				mask |= 1 << (i - 1)
			}
		}
		if mask != expected {
			t.Fatalf("scope %q changed %d", scope, mask)
		}
	}
}

func TestPrivateFirstImport(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	input := []byte(`[{"code":"DEMO-123","height":1080}]`)
	if err = importFeed(db, input); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE candidate_events SET at=1234 WHERE action='import'"); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, input); err != nil {
		t.Fatal(err)
	}
	for _, private := range []bool{true, false} {
		rows, err := rankedShortlist(db, nil, nil, private)
		if err != nil || len(rows) != 1 {
			t.Fatal(err)
		}
		if private && (rows[0].Summary == nil || rows[0].Summary.FirstImportedAt != 1234) {
			t.Fatal("重复导入改变了首次发现时间")
		}
		if !private && rows[0].Summary != nil {
			t.Fatal("普通库不应展示私有候选摘要")
		}
	}
}

func TestDiscoveryHomeIndependentOfReview(t *testing.T) {
	rows := []shortlistEntry{
		{ID: 1, Suggestion: "approve", Score: 0},
		{ID: 2, Suggestion: "archive", Score: 3},
		{ID: 3, Suggestion: "review", Interest: &candidateInterest{Choice: "want"}, Score: -1},
		{ID: 4, Suggestion: "review", Score: 0},
	}
	for n := 0; n < 2; n++ {
		orderDiscoveryHome(rows)
		for i, id := range []int64{3, 2, 4, 1} {
			if rows[i].ID != id {
				t.Fatal("首页受审核分组影响")
			}
		}
		rows[1].Suggestion = "approve"
		rows[3].Suggestion = "archive"
	}
}
