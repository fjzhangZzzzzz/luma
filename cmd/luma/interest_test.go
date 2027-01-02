package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInterestGuardAndUndo(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	if e = importFeed(db, []byte(`[{"code":"S-1","height":1080}]`)); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	registerInterest(mux, db)
	const origin = "http://127.0.0.1:18096"
	call := func(local bool, site, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", origin+"/api/v1/review/interest", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:55000"
		r.Header.Set("Origin", site)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		var h http.Handler = mux
		if local {
			h = localInsights(mux)
		}
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	const want = `{"id":1,"choice":"want","version":0}`
	call(false, origin, want, 403)
	call(true, "https://example.invalid", want, 403)
	call(true, origin, `{"id":1,"choice":"approve","version":0}`, 400)
	call(true, origin, `{"id":1,"choice":"skip"}`, 400)
	call(true, origin, `{"id":1,"choice":"want","scope":"invalid","version":0}`, 400)
	call(true, origin, `{"id":1,"choice":"want","scope":"cast","version":0}`, 204)
	if got, err := readInterests(db); err != nil || got[1].Scope != "cast" {
		t.Fatal("interest scope")
	}
	call(true, origin, want, 409)
	call(true, origin, `{"id":1,"choice":"skip","version":1}`, 204)
	call(true, origin, `{"id":1,"choice":"","version":2}`, 204)
	v, e := readInterests(db)
	if e != nil || v[1].Scope != "" || v[1].Version != 3 || v[1].Choice != "" {
		t.Fatal("undo")
	}
	if _, e = db.Exec("UPDATE candidates SET status='archived'"); e != nil {
		t.Fatal(e)
	}
	call(true, origin, `{"id":1,"choice":"want","version":3}`, 409)
	if rows, e := readInterests(db); e != nil || len(rows) != 0 {
		t.Fatal("archived choice visible")
	}
}
