package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalRefresh(t *testing.T) {
	calls := 0
	var h http.Handler
	call := func(body string, change func(*http.Request)) int {
		r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/library/rescan", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:9999"
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("Content-Type", "application/json")
		if change != nil {
			change(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	h = localRefresh(http.NotFoundHandler(), func() bool {
		calls++
		if calls == 1 && call("{}", nil) != 409 {
			t.Fatal("concurrent refresh accepted")
		}
		return calls == 2
	})
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "example.invalid" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:88" },
		func(r *http.Request) { r.Method = "GET" },
		func(r *http.Request) { r.URL.RawQuery = "path=elsewhere" },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Add("Content-Type", "application/json") },
	} {
		if call("{}", change) != 403 {
			t.Fatal("invalid request accepted")
		}
	}
	if call(`{"path":"elsewhere"}`, nil) != 400 || calls != 0 {
		t.Fatal("arbitrary input accepted")
	}
	if call("{}", nil) != 503 || call("{}", nil) != 204 || calls != 2 {
		t.Fatal("incorrect refresh status", calls)
	}
}
