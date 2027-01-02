package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

func TestAdvisorSelection(t *testing.T) {
	db := advisorDB(t)
	for i := 1; i <= 15; i++ {
		if _, err := db.Exec("INSERT INTO candidates(id,code,title,height,classic,qualified,story,subtitles) VALUES(?,?,?,1080,0,0,0,0)", i, fmt.Sprintf("TEST-%d", i), fmt.Sprintf("Film %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO candidate_interest VALUES(14,'skip',1); UPDATE candidates SET status='archived' WHERE id=15"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	payload := make(chan []string, 1)
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct{ Messages []struct{ Content string } }
		var data struct{ Candidates []advisorCandidate }
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) != 2 || json.Unmarshal([]byte(in.Messages[1].Content), &data) != nil {
			t.Error("invalid provider payload")
			return
		}
		var titles []string
		var scores []map[string]any
		for _, c := range data.Candidates {
			titles = append(titles, c.Title)
			scores = append(scores, map[string]any{"index": c.Index, "score": c.Index, "why": "适合"})
		}
		select {
		case payload <- titles:
		default:
			t.Error("unexpected extra provider call")
		}
		raw, _ := json.Marshal(scores)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(raw)}}}})
	}))
	defer svc.Close()
	m := http.NewServeMux()
	if err := registerAdvisor(m, db, svc.URL, "mock", "", false, false); err != nil {
		t.Fatal(err)
	}
	reject := func(ids string, status int) {
		t.Helper()
		if got := advisorPost(m, `{"confirm":true,"ids":`+ids+`}`, nil).Code; got != status {
			t.Errorf("ids %s: got %d, want %d", ids, got, status)
		}
		if calls.Load() != 0 {
			t.Fatalf("sent rejected selection %s to provider", ids)
		}
	}
	for _, ids := range []string{`null`, `[]`, `1`, `["1"]`, `[1,null]`, `[1.5]`, `[0]`, `[-1]`, `[1,2,1]`, `[1],"ids":[2]`, `[1,2,3,4,5,6,7,8,9,10,11,12,13]`} {
		reject(ids, 400)
	}
	for _, ids := range []string{`[14]`, `[1,14]`, `[1,15]`, `[1,16]`} {
		reject(ids, 409)
	}
	if _, err := db.Exec(versionsDDL); err != nil {
		t.Fatal(err)
	}
	reject("[1]", 409)
	if _, err := db.Exec("INSERT INTO plan_versions SELECT code,'opaque_' || id,'mkv',1080,1 FROM candidates"); err != nil {
		t.Fatal(err)
	}
	check := func(body string, want []int64) {
		t.Helper()
		w := advisorPost(m, body, nil)
		var result []advisorResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: invalid response, status %d", body, w.Code)
		}
		var ids []int64
		for _, x := range result {
			ids = append(ids, x.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Fatalf("%s: returned %v, want %v", body, ids, want)
		}
		select {
		case titles := <-payload:
			slices.Sort(titles)
			var expected []string
			for _, id := range want {
				expected = append(expected, fmt.Sprintf("Film %02d", id))
			}
			if !slices.Equal(titles, expected) {
				t.Fatalf("%s: sent %v, want %v", body, titles, expected)
			}
		default:
			t.Fatal("missing provider request")
		}
	}
	check(`{"confirm":true,"ids":[1]}`, []int64{1})
	check(`{"confirm":true,"ids":[1,13]}`, []int64{1, 13})
	check(`{"confirm":true,"ids":[1,2,3,4,5,6,7,8,9,10,11,12]}`, []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	check(`{"confirm":true}`, []int64{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13})
}
