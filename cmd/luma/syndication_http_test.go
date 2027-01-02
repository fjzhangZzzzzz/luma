package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSyndicationHTTP(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const rss = `<rss version="2.0"><channel><title>Feed</title><item><title>TEST-123</title></item></channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			if r.Header.Get("Accept") != "application/rss+xml, application/atom+xml, application/xml, text/xml" {
				t.Error("unexpected syndication Accept header")
			}
			w.Header().Set("Content-Type", "application/rss+xml; charset=UTF-8")
			io.WriteString(w, rss)
		case "/wrong-type":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, rss)
		case "/redirect":
			http.Redirect(w, r, "/trap", http.StatusFound)
		case "/json":
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, `[{"code":"TEST-456"}]`)
		default:
			t.Error("unexpected secondary request")
		}
	}))
	defer srv.Close()
	for _, route := range []string{"/wrong-type", "/redirect", "/json"} {
		if err := discoverSyndication(t.Context(), db, srv.URL+route); !errors.Is(err, errDiscovery) {
			t.Fatalf("%s returned %v", route, err)
		}
	}
	if err := discover(t.Context(), db, srv.URL+"/json"); !errors.Is(err, errDiscovery) {
		t.Fatalf("JSON discovery accepted XML media type or returned unexpected error: %v", err)
	}
	for range 2 {
		if err := discoverSyndication(t.Context(), db, srv.URL+"/feed"); err != nil {
			t.Fatal(err)
		}
	}
	var code string
	var count, events int
	err = db.QueryRow("SELECT min(code), count(*), (SELECT count(*) FROM candidate_events) FROM candidates").Scan(&code, &count, &events)
	if err != nil || code != "TEST-123" || count != 1 || events != 1 {
		t.Fatal(code, count, events, err)
	}
}

func TestDiscoveryFailureCategories(t *testing.T) {
	for status, want := range map[int]string{401: "restricted", 403: "restricted", 302: "redirect", 429: "limited", 500: "unavailable", 200: "format"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(status)
			io.WriteString(w, "PRIVATE")
		}))
		err := fetchSubscription(t.Context(), srv.URL+"/private", func([]byte) error { t.Fatal("invalid payload applied"); return nil })
		srv.Close()
		if !errors.Is(err, errDiscovery) || discoveryFailure("feed", err) != "feed:"+want {
			t.Errorf("status %d unexpected classification", status)
		}
	}
}
