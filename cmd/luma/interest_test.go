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

func TestPreviewLimits(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerInterest(mux, db)
	const origin = "http://127.0.0.1:18096"
	request := func(body string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, origin+"/api/v1/review/preview-limits", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:55000"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		localInsights(mux).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, want)
		}
		return w.Body.String()
	}
	request("", 404)
	if _, err = db.Exec("CREATE TABLE private_library(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	const body = `{"tasks":4,"bytes":4294967296,"parallel":2,"version":0}`
	request(body, 200)
	request(body, 409)
	request(strings.Replace(body, "4294967296", "-1", 1), 400)
	request(strings.Replace(body, "4294967296", "9007199254740992", 1), 400)
	request(strings.Replace(body, "}", `,"enabled":true}`, 1), 400)
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(request("", 200), `"bytes":4294967296`) {
		t.Fatal("额度未保留")
	}
	start := `{"tasks":2,"bytes":100,"parallel":1,"version":1,"newOnly":true}`
	if !strings.Contains(request(start, 200), `"newOnly":true`) {
		t.Fatal("未开始预演")
	}
	request(start, 409)
	if err = initQueue(db); err != nil || !strings.Contains(request("", 200), `"newOnly":true`) {
		t.Fatal("预演状态丢失")
	}
	if !strings.Contains(request(`{"tasks":2,"bytes":100,"parallel":1,"version":2,"newOnly":false}`, 200), `"newOnly":false`) {
		t.Fatal("未停止预演")
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM dispatch_outbox").Scan(&n); err != nil || n != 0 {
		t.Fatal("预演不应派发")
	}
}
