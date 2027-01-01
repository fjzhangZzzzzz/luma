package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDurableState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.sqlite")
	items := []item{{metadata{}, nil, "sample.mp4", "Local", "a", nil}}
	db, e := openStore(path, items)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close() }()
	submit := func(origin, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/state", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		server(nil, db).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	const app = "http://127.0.0.1:18096"
	const favorite = `{"action":"favorite","id":"a","favorite":true}`
	submit("https://example.org", favorite, 403)
	submit(app, `{"action":"progress","id":"a","t":7,"d":2}`, 400)
	submit(app, `{"action":"rating","id":"a","reason":"invalid"}`, 400)
	submit(app, favorite, 204)
	submit(app, `{"action":"rating","id":"a","rating":"like","reason":"story"}`, 204)
	submit(app, `{"action":"rating-only","id":"a","rating":"invalid"}`, 400)
	submit(app, `{"action":"rating-only","id":"a","rating":"dislike"}`, 204)
	submit(app, `{"action":"reason-only","id":"a","reason":"invalid"}`, 400)
	submit(app, `{"action":"reason-only","id":"a","reason":"cast"}`, 204)
	submit(app, `{"action":"progress","id":"a","t":4.25,"d":10}`, 204)
	reopen := func(rows []item) {
		db.Close()
		db, e = openStore(path, rows)
		if e != nil {
			t.Fatal(e)
		}
	}
	reopen(nil)
	submit(app, favorite, 404)
	m, e := readStates(db)
	if e != nil || len(m) != 0 {
		t.Fatal("inactive media exposed")
	}
	reopen(items)
	m, e = readStates(db)
	if e != nil || m["a"].T != 4.25 || m["a"].Rating != "dislike" || m["a"].Reason != "cast" || !m["a"].Favorite {
		t.Fatal(e, m)
	}
	submit(app, `{"action":"clear"}`, 204)
	m, e = readStates(db)
	if e != nil || m["a"].T != 0 || !m["a"].Favorite || m["a"].Reason != "cast" {
		t.Fatal(e, m)
	}
}
