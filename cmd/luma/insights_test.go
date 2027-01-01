package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestInsights(t *testing.T) {
	movie := metadata{Title: "Private sample", Year: "2020", Plot: "An isolated demonstration plot for this test.", Actors: []string{"A"}}
	cast := metadata{Actors: []string{"A"}}
	items := []item{
		{ID: "seed", details: cast},
		{ID: "a", details: movie}, {ID: "b", details: movie},
		{ID: "old", details: cast}, {ID: "new", details: cast},
		{ID: "archived", Name: "TEST-1.mp4", details: cast},
	}
	file := filepath.Join(t.TempDir(), "local.sqlite")
	db, e := openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close() }()
	var handler http.Handler
	const host = "127.0.0.1:18196"
	register := func() {
		mux := http.NewServeMux()
		if err := registerInsights(mux, db, items); err != nil {
			t.Fatal(err)
		}
		handler = loopbackPort(host, mux)
	}
	register()
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE media SET favorite=1 WHERE id='seed';UPDATE media SET position=7 WHERE id='old'")
	if e = importFeed(db, []byte(`[{"code":"TEST-1"}]`)); e != nil {
		t.Fatal(e)
	}
	exec("UPDATE candidates SET status='archived'")
	call := func(body string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "http://"+host+"/api/v1/insights", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:4444"
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s got %d, want %d", body, w.Code, want)
		}
		return w.Body.String()
	}
	summary := func(want insightSummary) {
		t.Helper()
		raw := call("", 200)
		var got insightSummary
		if json.Unmarshal([]byte(raw), &got) != nil || got != want || strings.Contains(raw, "Private") || strings.Contains(raw, "seed") {
			t.Fatalf("got %s, want %+v", raw, want)
		}
	}
	const show = `{"action":"show","ids":["a","old","new"]}`
	summary(insightSummary{})
	call(show, 409)
	call(`{"action":"enable"}`, 204)
	for _, body := range []string{
		`{"action":"show","ids":[]}`, `{"action":"show","ids":["a","a"]}`, `{"action":"show","ids":null}`,
		`{"action":"show","ids":["a","b","c","d","e","f","g","h","i","j","k","l","m"]}`,
		`{"action":"reset","ids":[]}`, `{"action":"disable","action":"enable"}`, `{"action":"show","ids":["a"],"extra":1}`,
		show + "{}", strings.Repeat(" ", 2048) + show,
	} {
		call(body, 400)
	}
	for _, id := range []string{"seed", "archived", "b", "unknown"} {
		call(`{"action":"show","ids":["a","`+id+`"]}`, 409)
	}
	summary(insightSummary{Enabled: true})
	call(show, 204)
	call(`{"action":"show","ids":["a"]}`, 204)
	summary(insightSummary{Enabled: true, Shown: 3})
	exec("UPDATE media SET rating='dislike',reason='subtitles' WHERE id='b'; UPDATE media SET position=2 WHERE id='new';UPDATE media SET rating='like' WHERE id='old'")
	call(show, 409)
	summary(insightSummary{Enabled: true, Shown: 3, Rated: 2, Liked: 1, Disliked: 1, Technical: 1, Repeated: 1, Discovered: 2})
	exec("UPDATE media SET rating='like',reason='story' WHERE id='b'")
	summary(insightSummary{Enabled: true, Shown: 3, Rated: 2, Liked: 2, Discovered: 2})
	call(`{"action":"disable"}`, 204)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	register()
	summary(insightSummary{Shown: 3, Rated: 2, Liked: 2, Discovered: 2})
	call(`{"action":"show","ids":["new"]}`, 409)
	call(`{"action":"enable"}`, 204)
	call(`{"action":"reset"}`, 204)
	summary(insightSummary{})
	var rating string
	if e = db.QueryRow("SELECT rating FROM media WHERE id='b'").Scan(&rating); e != nil || rating != "like" {
		t.Fatal("reset changed feedback")
	}
}

func TestInsightsBoundary(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	mux := http.NewServeMux()
	if e = registerInsights(mux, db, nil); e != nil {
		t.Fatal(e)
	}
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Origin", "http://example.invalid") },
		func(r *http.Request) { r.Header.Add("Origin", "http://127.0.0.1:18096") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Host = "other.invalid" },
		func(r *http.Request) { r.Method = "GET"; r.RemoteAddr = "192.0.2.10:4444" },
		func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		func(r *http.Request) {
			*r = *r.WithContext(context.WithValue(r.Context(), guestKey{}, guestAccess{Device: 1}))
		},
	} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/insights", strings.NewReader(`{"action":"enable"}`))
		req.RemoteAddr = "127.0.0.1:4444"
		req.Header.Set("Origin", "http://127.0.0.1:18096")
		req.Header.Set("Content-Type", "application/json")
		edit(req)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("unexpected %d", w.Code)
		}
	}
}
