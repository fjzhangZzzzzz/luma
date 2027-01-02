package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const discoveryOrigin = "http://127.0.0.1:18096"
const discoveryConfirm = `{"confirm":true}`

func discoveryRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, discoveryOrigin+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:4567"
	r.Header.Set("Origin", discoveryOrigin)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func discoveryCall(t *testing.T, h http.Handler, method, body string, want int) discoveryStatus {
	t.Helper()
	r := discoveryRequest(method, "/api/v1/review/discovery", body)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s got %d, want %d with no-store", method, w.Code, want)
	}
	var status discoveryStatus
	if want != 200 {
		if w.Body.Len() != 0 {
			t.Fatal("unexpected error details")
		}
		return status
	}
	d := json.NewDecoder(w.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&status); err != nil || d.Decode(new(any)) != io.EOF {
		t.Fatalf("unexpected status payload: %v", err)
	}
	return status
}

func TestDiscoveryMonitorAccess(t *testing.T) {
	m := &discoveryMonitor{run: func(bool) []string { t.Fatal("unexpected refresh"); return nil }}
	shared := m.wrap(http.NotFoundHandler())
	admin := localInsights(shared)
	discoveryCall(t, shared, "GET", "", 403)
	discoveryCall(t, shared, "POST", discoveryConfirm, 403)
	discoveryCall(t, admin, "DELETE", discoveryConfirm, 403)
	for _, body := range []string{`{}`, `{"confirm":false}`, `{"confirm":true,"confirm":true}`, `{"confirm":true,"url":"https://private.invalid/token"}`, discoveryConfirm + "{}", strings.Repeat(" ", 128) + discoveryConfirm} {
		discoveryCall(t, admin, "POST", body, 400)
	}
	for _, tc := range []struct {
		h              http.Handler
		remote, header string
	}{
		{shared, "127.0.0.1:1234", ""},
		{admin, "192.0.2.1:1234", ""},
		{admin, "127.0.0.1:1234", "1"},
	} {
		for _, path := range []string{"/api/v1/library", "/api/v1/review/discovery"} {
			method := "GET"
			if path != "/api/v1/library" {
				method = "POST"
			}
			r := discoveryRequest(method, path, discoveryConfirm)
			r.RemoteAddr = tc.remote
			if method == "POST" {
				r.Header.Set("Origin", "https://example.invalid")
			}
			w := httptest.NewRecorder()
			tc.h.ServeHTTP(w, r)
			if path == "/api/v1/library" {
				if got := w.Header().Get("X-Luma-Discovery"); got != tc.header {
					t.Errorf("header got %q want %q", got, tc.header)
				}
			} else if w.Code != 403 {
				t.Errorf("unsafe POST got %d", w.Code)
			}
		}
	}
}

func TestDiscoveryMonitorRefresh(t *testing.T) {
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	calls := 0
	m := &discoveryMonitor{interval: 5 * time.Minute, run: func(reload bool) []string {
		calls++
		if calls == 1 {
			close(started)
			<-release
			return nil
		}
		if !reload {
			t.Error("manual refresh omitted local inputs")
		}
		if calls == 2 {
			return []string{"localFeed", "versions"}
		}
		return []string{}
	}}
	h := localInsights(m.wrap(http.NotFoundHandler()))
	go func() { done <- m.poll(false, false) }()
	<-started
	func() {
		defer close(release)
		if !discoveryCall(t, h, "GET", "", 200).Running {
			t.Error("scheduled poll invisible")
		}
		discoveryCall(t, h, "POST", discoveryConfirm, 409)
	}()
	if <-done != 200 {
		t.Fatal("scheduled poll failed")
	}
	post := discoveryCall(t, h, "POST", discoveryConfirm, 200)
	get := discoveryCall(t, h, "GET", "", 200)
	for _, s := range []discoveryStatus{post, get} {
		if s.Running || s.Finished <= 0 || s.Finished != post.Finished || s.Interval != 300 || len(s.Failed) != 2 || s.Failed[0] != "localFeed" || s.Failed[1] != "versions" {
			t.Fatalf("unexpected partial result %+v", s)
		}
	}
	discoveryCall(t, h, "POST", discoveryConfirm, 429)
	if m.poll(true, false) != 200 || calls != 3 || len(discoveryCall(t, h, "GET", "", 200).Failed) != 0 {
		t.Fatal("scheduled recovery failed")
	}
	m.lastManual = time.Now().Add(-2 * time.Minute)
	discoveryCall(t, h, "POST", discoveryConfirm, 200)
	if calls != 4 {
		t.Fatalf("got %d refreshes", calls)
	}
}

func TestRetryUnavailableListing(t *testing.T) {
	calls := 0
	m := &discoveryMonitor{run: func(bool) []string { return []string{"listing:unavailable", "feed:restricted"} }, retryListing: func() error { calls++; return nil }}
	m.poll(false, false)
	first := m.generation
	m.poll(true, true)
	m.retryUnavailableListing(first)
	if calls != 0 {
		t.Fatal("过期补查不应执行")
	}
	m.retryUnavailableListing(m.generation)
	if calls != 1 || len(m.status.Failed) != 1 || m.status.Failed[0] != "feed:restricted" || m.status.Running {
		t.Fatal("补查应保留其他来源错误")
	}
	for _, reason := range []string{"restricted", "limited", "rejected", "redirect", "format", "response"} {
		m.status.Failed = []string{"listing:" + reason}
		m.retryUnavailableListing(m.generation)
	}
	if calls != 1 {
		t.Fatal("禁止补查非暂时性错误")
	}
}
