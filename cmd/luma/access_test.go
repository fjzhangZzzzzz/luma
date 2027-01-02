package main

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testWebPassword = "local-tests-only-abcDEF_1234567890!"

func TestWebAccessTLS(t *testing.T) {
	var now atomic.Int64
	now.Store(time.Now().Unix())
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:18096" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Luma-Device") != "" || (r.Method == "POST" && r.Header.Get("Origin") != "http://127.0.0.1:18096") {
			t.Error("unsafe forwarding")
		}
		w.WriteHeader(204)
	})
	var h http.Handler
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	var err error
	h, err = authenticatedWeb(next, s.Listener.Addr().String(), testWebPassword)
	if err != nil {
		t.Fatal(err)
	}
	h.(*webAccess).now = func() time.Time { return time.Unix(now.Load(), 0) }
	s.StartTLS()
	defer s.Close()
	c := s.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var cookie *http.Cookie
	call := func(method, path, origin, password string, want int) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(url.Values{"password": {password}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer hidden")
		req.Header.Set("X-Luma-Device", "disconnect")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(b), testWebPassword) {
			t.Fatalf("%s %s: got %d, want %d", method, path, resp.StatusCode, want)
		}
		return resp
	}
	call("GET", "/", "", "", 303)
	if call("GET", "/login", "", "", 200).Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatal("login form policy")
	}
	call("GET", "/api/v1/library", "", "", 401)
	call("POST", "/login", "", testWebPassword, 403)
	call("POST", "/login", "https://elsewhere.invalid", testWebPassword, 403)
	call("POST", "/login?password=test", s.URL, testWebPassword, 400)
	for i := 0; i < 5; i++ {
		call("POST", "/login", s.URL, "wrong", 401)
	}
	call("POST", "/login", s.URL, testWebPassword, 429)
	now.Add(60)
	login := func() {
		call("POST", "/login", "null", testWebPassword, 403)
		res := call("POST", "/login", s.URL, testWebPassword, 303)
		if res.Header.Get("Referrer-Policy") != "same-origin" {
			t.Fatal("form origin policy")
		}
		if len(res.Cookies()) != 1 {
			t.Fatal("missing session cookie")
		}
		cookie = res.Cookies()[0]
		if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Domain != "" || cookie.Path != "/" || cookie.MaxAge != 43200 || cookie.Name != webSessionCookie || len(cookie.Value) < 24 {
			t.Fatal("unsafe cookie")
		}
	}
	login()
	if call("GET", "/", "", "", 204).Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatal("logout form policy")
	}
	call("POST", "/api/v1/state", "", "", 403)
	call("POST", "/api/v1/state", "https://cross-site.invalid", "", 403)
	call("POST", "/api/v1/state", s.URL, "", 204)
	for _, p := range []string{"device", "linked", "pair", "device/1", "%64evice", "a/../device", "queue", "plan", "shortlist", "dispatch", "dispatch/reconcile", "review/actors", "candidate-details/1", "candidate-cover/1", "staging/1/id", "advisor", "receiver", "insights", "media/id/extra", "future-admin"} {
		call("GET", "/api/v1/"+p, "", "", 403)
	}
	for _, p := range []string{"/recommend.js", "/subtitles.js", "/api/v1/recommendations", "/api/v1/media/id", "/api/v1/compatible/id?start=15", "/api/v1/backdrop/id", "/api/v1/poster/id"} {
		call("GET", p, "", "", 204)
	}
	call("HEAD", "/api/v1/media/id", "", "", 204)
	for _, p := range []string{"queue", "plan", "dispatch", "dispatch/reconcile", "review/actors", "candidate-details/1/translate", "staging/import", "media/id"} {
		call("POST", "/api/v1/"+p, s.URL, "", 403)
	}
	call("GET", "/logout", "", "", 405)
	call("POST", "/logout", "https://cross-site.invalid", "", 403)
	call("GET", "/api/v1/library", "", "", 204)
	if res := call("POST", "/logout", s.URL, "", 303); len(res.Cookies()) != 1 || res.Cookies()[0].MaxAge != -1 {
		t.Fatal("cookie not cleared")
	}
	call("GET", "/api/v1/library", "", "", 401)
	call("GET", "/api/v1/session", "", "", 401)
	login()
	now.Add(int64(webSessionTTL.Seconds()) - 1)
	probe := call("GET", "/api/v1/session", "", "", 204)
	if probe.Header.Get("X-Luma-Session-Millis") != "1000" || len(probe.Cookies()) != 0 {
		t.Fatal("probe changed lifetime")
	}
	now.Add(1)
	call("GET", "/api/v1/session", "", "", 401)
	call("GET", "/api/v1/library", "", "", 401)
}

func TestWebAccessBoundary(t *testing.T) {
	const host = "luma.example:8443"
	for _, bad := range []string{"", "https://luma.example", "luma.example/", "luma.example@elsewhere", "host:99999", "host:", "host:0", "host:bogus", "*.example", "a..b"} {
		if _, e := authenticatedWeb(http.NotFoundHandler(), bad, testWebPassword); e == nil {
			t.Fatal("accepted invalid host")
		}
	}
	for _, bad := range []string{"", "short", strings.Repeat("x", 64), testWebPassword + "\n"} {
		if _, e := authenticatedWeb(http.NotFoundHandler(), host, bad); e == nil {
			t.Fatal("accepted weak secret")
		}
	}
	h, e := authenticatedWeb(http.NotFoundHandler(), host, testWebPassword)
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.TLS = nil; r.Header.Set("X-Forwarded-Proto", "https") },
		func(r *http.Request) { r.Host = "other.example" },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) {
			r.Header.Add("Origin", "https://"+host)
			r.Header.Add("Origin", "https://other.invalid")
		},
	} {
		r := httptest.NewRequest("GET", "/login", nil)
		r.Host = host
		r.TLS = &tls.ConnectionState{}
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("boundary violation")
		}
	}
}

func TestPrivateSessionRevocation(t *testing.T) {
	const host = "127.0.0.1:19333"
	const origin = "https://" + host
	started := make(chan struct{})
	stopped := make(chan bool, 1)
	h, err := privateWeb(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/queue" {
			w.WriteHeader(200)
			return
		}
		close(started)
		<-r.Context().Done()
		_, err := w.Write([]byte("after logout"))
		stopped <- err != nil
	}), host, testWebPassword)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, origin+path, strings.NewReader(url.Values{"password": {testWebPassword}}.Encode()))
		r.RemoteAddr = "127.0.0.1:50001"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if request("GET", "/api/v1/queue", nil).Code != 401 {
		t.Fatal("unauthenticated review")
	}
	login := request("POST", "/login", nil)
	if login.Code != 303 || len(login.Result().Cookies()) != 1 {
		t.Fatal("login failed")
	}
	cookie := login.Result().Cookies()[0]
	if cookie.Name == webSessionCookie || !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("session scope")
	}
	other := *cookie
	other.Name = webSessionCookie
	if request("GET", "/api/v1/queue", &other).Code != 401 || request("GET", "/api/v1/queue", cookie).Code != 200 {
		t.Fatal("cookie isolation")
	}
	go request("GET", "/api/v1/media/fixture", cookie)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stream not started")
	}
	if request("POST", "/logout", cookie).Code != 303 || request("GET", "/api/v1/queue", cookie).Code != 401 {
		t.Fatal("session still valid")
	}
	select {
	case rejected := <-stopped:
		if !rejected {
			t.Fatal("stream continued")
		}
	case <-time.After(time.Second):
		t.Fatal("stream not canceled")
	}
}
