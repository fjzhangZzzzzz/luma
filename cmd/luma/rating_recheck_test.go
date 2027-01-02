package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecheckRatingsIsScopedAndAtomic(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[
 {"code":"A-1","height":720,"ratings":[{"source":"Survey","score":8,"votes":20}]},
 {"code":"A-2","height":720,"ratings":[{"source":"Survey","score":9}]},
 {"code":"A-3","height":480,"ratings":[{"source":"Survey","score":9,"votes":40}]},
 {"code":"A-4","height":720,"ratings":[{"source":"Survey","score":9,"votes":40}]},
 {"code":"A-5","height":720,"ratings":[{"source":"Survey","score":9,"votes":40}]}
 ]`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE candidates SET status='archived' WHERE id=4"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerRanking(mux, nil, db)
	const origin = "http://127.0.0.1:18096"
	call := func(h http.Handler, ids, rule, from string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", origin+"/api/v1/review/recheck", strings.NewReader(`{"rule":"`+rule+`","ids":`+ids+`}`))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Origin", from)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", ids, w.Code, want)
		}
	}
	const rule = "survey:8:20"
	h := localInsights(mux)
	call(mux, "[1]", rule, origin, 403)
	call(h, "[1]", rule, "https://example.org", 403)
	call(h, "[1]", "survey:8:-1", origin, 400)
	for _, ids := range []string{"[1,1]", "[1,2]", "[1,3]", "[1,4]", "[1,99]"} {
		call(h, ids, rule, origin, 409)
	}
	for _, bad := range []string{"survey:8:21", "survey:8.1:20", "other:8:20"} {
		call(h, "[1]", bad, origin, 409)
	}
	call(h, "[1,5]", rule, origin, 204)
	call(h, "[1,5]", rule, origin, 409)
	for _, q := range []string{"SELECT count(*) FROM candidates WHERE qualified=1 AND status='pending'", "SELECT count(*) FROM rating_matches", "SELECT count(*) FROM candidate_events WHERE action='rating-qualified'"} {
		var n int
		if err = db.QueryRow(q).Scan(&n); err != nil || n != 2 {
			t.Fatalf("%s %d %v", q, n, err)
		}
	}
}
