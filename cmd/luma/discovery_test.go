package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscovery(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/feed.json" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/json" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `[{"code":"test_1","height":1080},{"code":"TEST-1"},{"code":"TEST-2"}]`)
	}))
	defer srv.Close()
	ctx := context.Background()
	if e = discover(ctx, db, ""); e != nil {
		t.Fatal(e)
	}
	if e = discover(ctx, db, srv.URL+"/feed.json"); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE candidates SET status='archived' WHERE code='TEST-1'"); e != nil {
		t.Fatal(e)
	}
	if e = discover(ctx, db, srv.URL+"/feed.json"); e != nil {
		t.Fatal(e)
	}
	var n, events, archived int
	e = db.QueryRow("SELECT count(*),(SELECT count(*) FROM candidate_events),sum(status='archived') FROM candidates").Scan(&n, &events, &archived)
	if e != nil || n != 2 || events != 2 || archived != 1 || calls.Load() != 3 {
		t.Fatal("retry or decision preservation failed")
	}
}

func TestDiscoveryLimits(t *testing.T) {
	for _, endpoint := range []string{"http://localhost/feed", "http://192.168.1.1/", "http://127.0.0.1@outside.invalid/", "https://demo.invalid/feed?token=abc", "https://demo.invalid/feed?", "https://demo.invalid/#", "https://demo.invalid/%2e%2e/", "https://demo.invalid/a/../b", "https://demo.invalid/a//b", "https://demo.invalid:65536", "https://a.invalid\\x", "file:///tmp/feed", "/feed"} {
		if validDiscoveryURL(endpoint) {
			t.Error("accepted unsafe endpoint")
		}
	}
	for _, endpoint := range []string{"https://demo.invalid/feed.json", "http://127.0.0.1:12345", "http://[::1]/feed"} {
		if !validDiscoveryURL(endpoint) {
			t.Error("valid endpoint rejected")
		}
	}
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/trap", 302)
		case "/non-json":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "[]")
		case "/encoding":
			w.Header().Set("Content-Encoding", "gzip")
			io.WriteString(w, "[]")
		case "/large":
			w.(http.Flusher).Flush()
			io.WriteString(w, "[]"+strings.Repeat(" ", maxDiscoveryBytes))
		case "/download":
			io.WriteString(w, `[{"code":"ABC-1","url":"http://`+r.Host+`/trap"}]`)
		case "/invalid":
			io.WriteString(w, `[{"code":"ABC-1"},{"code":"../secret"}]`)
		case "/slow":
			<-r.Context().Done()
		default:
			t.Error("unexpected request to secondary resource")
		}
	}))
	defer srv.Close()
	for _, route := range []string{"/redirect", "/non-json", "/encoding", "/large", "/download", "/invalid", "/slow"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if route == "/slow" {
			cancel()
			ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
		}
		e = discover(ctx, db, srv.URL+route)
		cancel()
		if !errors.Is(e, errDiscovery) {
			t.Fatalf("missing sanitized failure for %s", route)
		}
	}
	var n int
	if e = db.QueryRow("SELECT count(*) FROM candidates").Scan(&n); e != nil || n != 0 {
		t.Fatal("invalid feed wrote data")
	}
}

func TestDiscoveryRatingRules(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[{"code":"DEMO-1","height":720,"ratings":[{"source":"Survey","score":8.5,"votes":50}]}]`)
	}))
	defer srv.Close()
	var rules ratingRules
	if err := rules.Set("Survey:8.2:50"); err != nil {
		t.Fatal(err)
	}
	if err := discover(t.Context(), db, srv.URL+"/feed.json", rules...); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM candidates WHERE qualified=1 AND status='pending'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
