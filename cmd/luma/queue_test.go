package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "queue.sqlite")
	var mux *http.ServeMux
	open := func() *sql.DB {
		db, e := openStore(file, nil)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { db.Close() })
		mux = http.NewServeMux()
		if e = registerQueue(mux, db); e != nil {
			t.Fatal(e)
		}
		return db
	}
	db := open()
	const route = "/api/v1/queue"
	post := func(body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", route, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: got %d want %d", body, w.Code, want)
		}
	}
	get := func(suffix string, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", route+suffix, nil))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("invalid response %d %s", w.Code, w.Body)
		}
	}
	const add = `{"action":"add","code":" test_123 ","title":"样片","height":720,"qualified":true,"story":true}`
	for _, headers := range [][2]string{{"", "application/json"}, {"http://127.0.0.1:18096", "text/plain"}, {"http://example.invalid", "application/json"}} {
		r := httptest.NewRequest("POST", route, strings.NewReader(add))
		r.Header.Set("Origin", headers[0])
		r.Header.Set("Content-Type", headers[1])
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("accepted untrusted write")
		}
	}
	for _, body := range []string{add + "{}", `{"action":"add","code":"../movie"}`, `{"action":"add","code":"AA","height":-1}`, `{"action":"add","code":"AA","url":"example"}`, `{"action":"download","id":1}`, strings.Repeat(" ", 32<<10) + add} {
		post(body, 400)
	}
	post(add, 204)
	post(`{"action":"add","code":"TEST-123"}`, 409)
	post(`{"action":"archive","id":42}`, 404)
	post(`{"action":"undo","id":1}`, 409)
	post(`{"action":"approve","id":1}`, 204)
	post(`{"action":"archive","id":1}`, 409)
	if e := db.Close(); e != nil {
		t.Fatal(e)
	}
	db = open()
	var items []queueItem
	get("", &items)
	if len(items) != 1 || items[0].Code != "TEST-123" || items[0].Status != "approved" || items[0].Suggestion != "approve" || !strings.Contains(items[0].Reason, "剧情片") {
		t.Fatal(items)
	}
	post(`{"action":"undo","id":1}`, 204)
	post(`{"action":"archive","id":1}`, 204)
	post(`{"action":"undo","id":1}`, 204)
	var events []queueEvent
	get("?audit=1", &events)
	if len(events) != 5 {
		t.Fatal(events)
	}
	for i, want := range []string{"pending", "archived", "pending", "approved", "pending"} {
		if events[i].Status != want || events[i].ID != 1 || events[i].At <= 0 {
			t.Fatal(events)
		}
	}
	if _, e := db.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON candidate_events BEGIN SELECT RAISE(ABORT,'test'); END`); e != nil {
		t.Fatal(e)
	}
	post(`{"action":"approve","id":1}`, 500)
	get("", &items)
	if items[0].Status != "pending" {
		t.Fatal("failed audit changed queue")
	}
}

func TestQueueQuality(t *testing.T) {
	for _, tc := range []struct {
		height             int
		classic, qualified bool
		want               string
	}{{0, false, false, "review"}, {480, true, true, "archive"}, {720, false, false, "archive"}, {720, true, false, "approve"}, {720, false, true, "approve"}, {1080, false, false, "approve"}, {2160, false, false, "approve"}} {
		for _, subs := range []bool{false, true} {
			q := queueItem{queueInput: queueInput{Height: tc.height, Classic: tc.classic, Qualified: tc.qualified, Subtitles: subs}}
			q.assess()
			if q.Suggestion != tc.want || q.Reason == "" {
				t.Fatal(q)
			}
		}
	}
}
