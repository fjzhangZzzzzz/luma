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
	if _, err = db.Exec("UPDATE linked_devices SET expires=0"); err != nil {
		t.Fatal(err)
	}
	if linked() != 401 {
		t.Fatal("expired")
	}
	if _, err = db.Exec("UPDATE linked_devices SET expires=?", time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if confirm("disconnect") != 204 || linked() != 401 {
		t.Fatal("revoke")
	}
	p, err = loadPairing(db)
	if err != nil {
		t.Fatal(err)
	}
	d = p.device(http.NotFoundHandler())
	if linked() != 401 {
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
	pair, err := loadPairing(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO linked_devices(digest,expires) VALUES(?,?)", digest[:], time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	api := pair.device(server([]item{x}, db))
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{"GET", "queue", 403}, {"POST", "queue", 403}, {"GET", "plan", 403}, {"GET", "shortlist", 403}, {"GET", "candidate-cover/1", 403}, {"GET", "candidate-details/1", 403}, {"GET", "dispatch", 403}, {"POST", "dispatch", 403}, {"GET", "library", 200}, {"GET", "media/demo", 200}, {"GET", "state", 200}, {"POST", "state", 204},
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

func TestDeviceMigrationAndCapacity(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	digest := sha256.Sum256([]byte("old-token"))
	if _, e = db.Exec("CREATE TABLE paired_device(id INTEGER PRIMARY KEY CHECK(id=1),digest BLOB NOT NULL,expires INTEGER NOT NULL); INSERT INTO paired_device VALUES(1,?,?)", digest[:], time.Now().Add(time.Hour).Unix()); e != nil {
		t.Fatal(e)
	}
	var web, api http.Handler
	reload := func() {
		p, e := loadPairing(db)
		if e != nil {
			t.Fatal(e)
		}
		web = p.web(http.NotFoundHandler())
		api = p.device(http.NotFoundHandler())
	}
	reload()
	call := func(h http.Handler, method, endpoint, key, val string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:"+endpoint, nil)
		if key != "" {
			req.Header.Set(key, val)
		}
		if key == "X-Luma-Device" {
			req.Header.Set("Origin", "http://127.0.0.1:18096")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	confirm := func(code string) int { return call(web, "POST", "18096/api/v1/device", "X-Luma-Device", code).Code }
	linked := func(token string) int {
		return call(api, "GET", "18097/api/v1/linked", "Authorization", "Bearer "+token).Code
	}
	list := func(n int) {
		t.Helper()
		w := call(web, "GET", "18096/api/v1/device", "", "")
		var items []map[string]int64
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != n {
			t.Fatalf("bad number of devices: %d", len(items))
		}
		for _, item := range items {
			if len(item) != 2 || item["id"] < 1 || item["expires"] <= time.Now().UnixMilli() {
				t.Fatal("invalid device fields")
			}
		}
	}
	if linked("old-token") != 204 {
		t.Fatal("session lost in migration")
	}
	list(1)
	if call(web, "GET", "18096/api/v1/device", "Origin", "http://example.invalid").Code != 403 || call(api, "GET", "18097/api/v1/device", "Authorization", "Bearer old-token").Code != 403 {
		t.Fatal("exposed device management")
	}
	type pending struct{ Code, Token string }
	start := func() pending {
		t.Helper()
		var x pending
		w := call(api, "POST", "18097/api/v1/pair", "X-Luma-Pair", "start")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &x) != nil || x.Token == "" || len(x.Code) != 6 {
			t.Fatal("pair request")
		}
		return x
	}
	var links []pending
	for i := 0; i < 8; i++ {
		links = append(links, start())
	}
	if call(api, "POST", "18097/api/v1/pair", "X-Luma-Pair", "start").Code != 429 {
		t.Fatal("pending limit")
	}
	for _, link := range links[:7] {
		if linked(link.Token) != 401 || confirm(link.Code) != 204 || linked(link.Token) != 204 {
			t.Fatal("parallel pairing")
		}
	}
	if confirm(links[7].Code) != 409 {
		t.Fatal("active device limit")
	}
	list(8)
	if confirm("disconnect:2") != 204 || linked(links[0].Token) != 401 || linked("old-token") != 204 || confirm("disconnect:2") != 404 {
		t.Fatal("wrong session revoked")
	}
	if confirm(links[7].Code) != 204 {
		t.Fatal("retry after targeted revoke")
	}
	reload()
	list(8)
	for _, link := range links[1:] {
		if linked(link.Token) != 204 {
			t.Fatal("restart lost session")
		}
	}
	if _, e = db.Exec("UPDATE linked_devices SET expires=0 WHERE id=1"); e != nil {
		t.Fatal(e)
	}
	list(7)
	if linked("old-token") != 401 || confirm(start().Code) != 204 {
		t.Fatal("expiry did not free slot")
	}
	list(8)
	var count int
	if e = db.QueryRow("SELECT count(*) FROM linked_devices WHERE length(digest)=32 AND typeof(digest)='blob'").Scan(&count); e != nil || count != 8 {
		t.Fatal("unexpected digest storage")
	}
	outstanding := start()
	if confirm("disconnect") != 204 || confirm(outstanding.Code) != 403 {
		t.Fatal("disconnect all")
	}
	reload()
	list(0)
	for _, link := range links {
		if linked(link.Token) != 401 {
			t.Fatal("revoked session restored")
		}
	}
}
