package main

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPairing(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := loadPairing(db)
	if err != nil {
		t.Fatal(err)
	}
	d := p.device(http.NotFoundHandler())
	web := p.web(http.NotFoundHandler())
	call := func(h http.Handler, port, path, key, value, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:"+port+"/api/v1/"+path, nil)
		r.Header.Set(key, value)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var v struct{ Code, Token string }
	w := call(d, "18097", "pair", "X-Luma-Pair", "start", "")
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Code) != 6 || v.Token == "" {
		t.Fatal("pair")
	}
	linked := func() int { return call(d, "18097", "linked", "Authorization", "Bearer "+v.Token, "").Code }
	confirm := func(code string) int {
		return call(web, "18096", "device", "X-Luma-Device", code, "http://127.0.0.1:18096").Code
	}
	if linked() != 401 || call(web, "18096", "device", "X-Luma-Device", v.Code, "https://example.org").Code != 403 || confirm("bad") != 403 || confirm(v.Code) != 204 || confirm(v.Code) != 403 || linked() != 204 {
		t.Fatal("approval")
	}
	p, err = loadPairing(db)
	if err != nil {
		t.Fatal(err)
	}
	d = p.device(http.NotFoundHandler())
	web = p.web(http.NotFoundHandler())
	if linked() != 204 {
		t.Fatal("restart")
	}
	p.until = time.Now().Add(-time.Second)
	if linked() != 401 {
		t.Fatal("expired")
	}
	p.until = time.Now().Add(time.Hour)
	if confirm("disconnect") != 204 || linked() != 401 {
		t.Fatal("revoke")
	}
	p, err = loadPairing(db)
	if err != nil || len(p.digest) != 0 {
		t.Fatal("revoked session restored")
	}
}

func TestDeviceLibrary(t *testing.T) {
	x := item{Name: "demo.mp4", Source: "Local", ID: "demo", open: func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("device credential forwarded")
		}
		w.Write([]byte("ok"))
	}}
	db, err := openStore(":memory:", []item{x})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	digest := sha256.Sum256([]byte("demo"))
	pair := &pairing{digest: digest[:], until: time.Now().Add(time.Minute)}
	api := pair.device(server([]item{x}, db))
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{"GET", "queue", 403}, {"GET", "library", 200}, {"GET", "media/demo", 200}, {"GET", "state", 200}, {"POST", "state", 204},
	} {
		for _, auth := range []bool{false, true} {
			req := httptest.NewRequest(test.method, "http://127.0.0.1:18097/api/v1/"+test.path, strings.NewReader(`{"action":"favorite","favorite":true,"id":"demo"}`))
			req.Header.Set("Content-Type", "application/json")
			want := 401
			if auth {
				req.Header.Set("Authorization", "Bearer demo")
				want = test.status
			}
			w := httptest.NewRecorder()
			api.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%s %d", test.path, w.Code)
			}
		}
	}
	m, err := readStates(db)
	if err != nil || !m["demo"].Favorite {
		t.Fatal("missing device feedback")
	}
}
