package main

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDispatchReconcile(t *testing.T) {
	var calls atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
	}))
	defer receiver.Close()
	file := filepath.Join(t.TempDir(), "reconcile.sqlite")
	db, mux := setupDispatch(t, file, receiver.URL)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	restart := func(endpoint string) {
		t.Helper()
		if e := db.Close(); e != nil {
			t.Fatal(e)
		}
		db, mux = setupDispatch(t, file, endpoint)
	}
	exec("UPDATE candidates SET status='approved'")
	receipt := rand.Text()
	v := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}}
	if code := reserveDispatch(db, v, receipt); code != 0 {
		t.Fatal(code)
	}
	body := strings.TrimSuffix(dispatchTestBody, "}") + `,"receipt":"` + receipt + `"}`
	request := func(method, text string) *http.Request {
		route := "/api/v1/dispatch"
		if method == "POST" {
			route += "/reconcile"
		}
		r := httptest.NewRequest(method, route, strings.NewReader(text))
		r.Host = "127.0.0.1:18096"
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://"+r.Host)
		return r
	}
	call := func(r *http.Request) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), receipt) || strings.Contains(w.Body.String(), "request_id") {
			t.Fatal("disclosed dispatch receipt")
		}
		for _, values := range w.Header() {
			for _, value := range values {
				if strings.Contains(value, receipt) {
					t.Fatal("receipt in header")
				}
			}
		}
		return w
	}
	history := func(status string, can, reconciled bool) {
		t.Helper()
		w := call(request("GET", ""))
		var entries []struct {
			ID                       int64
			Status                   string
			CanReconcile, Reconciled bool
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != 1 || entries[0].ID != 1 || entries[0].Status != status || entries[0].CanReconcile != can || entries[0].Reconciled != reconciled {
			t.Fatalf("unexpected history %d %+v", w.Code, entries)
		}
	}
	refuse := func(r *http.Request) {
		t.Helper()
		if code := call(r).Code; code < 400 || code > 499 {
			t.Fatalf("expected refusal, got %d", code)
		}
	}
	if code := call(request("POST", body)).Code; code != 409 {
		t.Fatalf("recent record got %d", code)
	}
	exec("UPDATE dispatch_outbox SET at=?", time.Now().Add(-time.Minute).UnixMilli())
	history("unknown", true, false)
	restart("")
	history("unknown", false, false)
	refuse(request("POST", body))
	restart(receiver.URL)
	history("unknown", true, false)
	remote := request("GET", "")
	remote.RemoteAddr = "192.0.2.1:12345"
	if w := call(remote); w.Code == 200 {
		var entries []struct{ CanReconcile bool }
		if json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != 1 || entries[0].CanReconcile {
			t.Fatal("remote history offered reconciliation")
		}
	}
	for _, field := range []string{"id", "sourceId", "target", "confirm", "receipt"} {
		var obj map[string]any
		if e := json.Unmarshal([]byte(body), &obj); e != nil {
			t.Fatal(e)
		}
		delete(obj, field)
		raw, e := json.Marshal(obj)
		if e != nil {
			t.Fatal(e)
		}
		refuse(request("POST", string(raw)))
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Add("Origin", "http://"+r.Host) },
		func(r *http.Request) { r.Header.Set("Origin", "http://example.invalid") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:12345" },
		func(r *http.Request) { r.Host = "example.invalid" },
	} {
		r := request("POST", body)
		modify(r)
		refuse(r)
	}
	for _, bad := range []string{
		strings.Replace(body, "true", `true,"extra":1`, 1), body + "{}", strings.Replace(body, "true", "false", 1),
		strings.Replace(body, "true", `true,"confirm":true`, 1),
		strings.Replace(body, `"receipt":`, `"receipt":"`+receipt+`","receipt":`, 1),
		strings.Replace(body, receipt, rand.Text(), 1),
		strings.Replace(body, `"id":1`, `"id":2`, 1),
		strings.Replace(body, "opaque_1", "opaque_2", 1),
		strings.Replace(body, "TEST-1.mkv", "TEST-2.mkv", 1),
	} {
		refuse(request("POST", bad))
	}
	exec("UPDATE candidates SET status='archived'")
	refuse(request("POST", body))
	exec("UPDATE candidates SET status='approved'")
	exec(`CREATE TRIGGER block_reconcile BEFORE INSERT ON candidate_events WHEN NEW.action='dispatch-reconciled' BEGIN SELECT RAISE(ABORT,'test'); END`)
	if code := call(request("POST", body)).Code; code < 400 {
		t.Fatal("missing audit did not abort")
	}
	history("unknown", true, false)
	exec("DROP TRIGGER block_reconcile")
	if code := call(request("POST", body)).Code; code != 204 {
		t.Fatalf("matching receipt got %d", code)
	}
	history("accepted", false, true)
	refuse(request("POST", body))
	restart(receiver.URL)
	history("accepted", false, true)
	refuse(request("POST", body))
	if dispatchCall(mux, dispatchTestBody).Code != 409 || calls.Load() != 0 {
		t.Fatal("reconciliation must never send or replay a dispatch")
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM candidate_events WHERE candidate=1 AND action='dispatch-reconciled' AND status='approved'").Scan(&n); e != nil || n != 1 {
		t.Fatal("missing or repeated audit", e)
	}
}

func TestDispatchNormalAcceptanceIsNotReconciliation(t *testing.T) {
	received := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Idempotency-Key")
		w.WriteHeader(202)
	}))
	defer srv.Close()
	db, mux := setupDispatch(t, filepath.Join(t.TempDir(), "accepted.sqlite"), srv.URL)
	if _, e := db.Exec("UPDATE candidates SET status='approved'"); e != nil {
		t.Fatal(e)
	}
	if dispatchCall(mux, dispatchTestBody).Code != 204 {
		t.Fatal("initial dispatch failed")
	}
	var receipt string
	select {
	case receipt = <-received:
	default:
		t.Fatal("receiver not called")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/dispatch", nil)
	r.Host = "127.0.0.1:18096"
	r.RemoteAddr = "127.0.0.1:12345"
	mux.ServeHTTP(w, r)
	var entries []struct {
		Status                   string
		Reconciled, CanReconcile bool
	}
	if w.Code != 200 || receipt == "" || strings.Contains(w.Body.String(), receipt) || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != 1 || entries[0].Status != "accepted" || entries[0].Reconciled || entries[0].CanReconcile {
		t.Fatal("ordinary acceptance mislabeled or receipt disclosed")
	}
}
