package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCandidateRatings(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	post := func(s string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/queue", strings.NewReader(s))
		if got := changeQueue(db, req, httptest.NewRecorder()); got != want {
			t.Fatalf("got %d want %d", got, want)
		}
	}
	const evidence = `"ratings":[{"source":"来源-A","score":0},{"source":"B","score":10,"votes":0},{"source":"C","score":9.1,"votes":123}]`
	post(`{"action":"add","code":"ABC-1","height":720,`+evidence+`}`, 204)
	post(`{"action":"approve","id":1,`+evidence+`}`, 400)
	for _, feed := range []string{
		`[{"code":"ABC-2","plot":"original"},{"code":"ABC-3"}]`,
		`[{"code":"ABC-2","plot":"replacement",` + evidence + `},{"code":"ABC-3",` + evidence + `}]`,
		`[{"code":"ABC-1","ratings":[{"source":"B","score":1}]}]`,
	} {
		if e := importFeed(db, []byte(feed)); e != nil {
			t.Fatal(e)
		}
	}
	for i := 1; i <= 3; i++ {
		var raw, status string
		var qualified bool
		if e := db.QueryRow("SELECT features,status,qualified FROM candidate_features JOIN candidates ON candidate=id WHERE id=?", i).Scan(&raw, &status, &qualified); e != nil {
			t.Fatal(e)
		}
		var v candidateFeatures
		if json.Unmarshal([]byte(raw), &v) != nil || len(v.Ratings) != 3 || v.Ratings[0].Votes != nil || v.Ratings[1].Votes == nil || *v.Ratings[1].Votes != 0 || v.Ratings[2].Votes == nil || *v.Ratings[2].Votes != 123 || v.Ratings[2].Score != 9.1 || i == 2 && v.Plot != "original" || qualified || status != "pending" {
			t.Fatal(raw, status, qualified)
		}
	}
	for _, bad := range []string{
		`null`, `[{}]`, `[{"source":"A"}]`, `[{"source":"A","score":null}]`,
		`[{"source":"a","score":7},{"source":"A","score":8}]`, `[{"source":"https://x","score":5}]`,
		`[{"source":"` + strings.Repeat("a", 33) + `","score":1}]`,
		`[{"source":"x","score":-1}]`, `[{"source":"x","score":10.1}]`,
		`[{"source":"x","score":1,"votes":null}]`, `[{"source":"x","score":1,"votes":-1}]`,
		`[{"source":"x","score":1,"votes":0.5}]`, `[{"source":"x","score":1,"votes":2147483648}]`,
		`[{"source":"x","score":1,"other":1}]`,
	} {
		body := `"code":"ABC-4","ratings":` + bad + `}`
		post(`{"action":"add",`+body, 400)
		if importFeed(db, []byte(`[{"code":"ABC-5"},{`+body+`]`)) == nil {
			t.Fatal(bad)
		}
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM candidates").Scan(&n); e != nil || n != 3 {
		t.Fatal(n, e)
	}
}

func TestCandidateRatingLimit(t *testing.T) {
	var values []string
	for _, source := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		values = append(values, `{"source":"`+source+`","score":5,"votes":2147483647}`)
		var ratings candidateRatings
		err := json.Unmarshal([]byte("["+strings.Join(values, ",")+"]"), &ratings)
		if (err == nil) != (len(values) <= 8) {
			t.Fatal(len(values), err)
		}
	}
}
