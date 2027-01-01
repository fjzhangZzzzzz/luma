package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const dispatchTestBody = `{"id":1,"sourceId":"opaque_1","target":"TEST-1.mkv","confirm":true}`

func dispatchCall(mux http.Handler, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/v1/dispatch", strings.NewReader(body))
	r.Header.Set("Origin", "http://127.0.0.1:18096")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func setupDispatch(t *testing.T, file, endpoint string) (*sql.DB, *http.ServeMux) {
	t.Helper()
	db, e := openStore(file, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	key := "synthetic-key"
	if endpoint == "" {
		key = ""
	}
	if e = registerQueue(mux, db); e != nil {
		t.Fatal(e)
	}
	if e = registerDispatch(mux, db, endpoint, key); e != nil {
		t.Fatal(e)
	}
	if e = importFeed(db, []byte(`[{"code":"TEST-1","title":"private"}]`)); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(versionsDDL); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO plan_versions VALUES('TEST-1','opaque_1','mkv',1080,1)"); e != nil {
		t.Fatal(e)
	}
	return db, mux
}

func TestDispatch(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var fields map[string]string
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-key" || r.Header.Get("Idempotency-Key") == "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 2 || fields["sourceId"] != "opaque_1" || fields["target"] != "TEST-1.mkv" {
			t.Error("unsafe dispatch")
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(202)
	}))
	defer srv.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	file := filepath.Join(t.TempDir(), "db.sqlite")
	db, mux := setupDispatch(t, file, srv.URL)
	if dispatchCall(mux, dispatchTestBody).Code != 409 {
		t.Fatal("pending item")
	}
	if _, e := db.Exec("UPDATE candidates SET status='approved'"); e != nil {
		t.Fatal(e)
	}
	for _, body := range []string{strings.Replace(dispatchTestBody, "true", "false", 1), strings.Replace(dispatchTestBody, "true", `false,"confirm":true`, 1), dispatchTestBody + "[]", strings.Replace(dispatchTestBody, "opaque_1", "https://invalid/path", 1), strings.Replace(dispatchTestBody, "true", "true,\"url\":\"x\"", 1)} {
		if dispatchCall(mux, body).Code != 400 {
			t.Fatal("invalid confirmation")
		}
	}
	for _, body := range []string{strings.Replace(dispatchTestBody, "opaque_1", "opaque_2", 1), strings.Replace(dispatchTestBody, "TEST-1", "../TEST-1", 1)} {
		if dispatchCall(mux, body).Code != 409 {
			t.Fatal("mismatch")
		}
	}
	if _, e := db.Exec("UPDATE plan_versions SET height=480"); e != nil {
		t.Fatal(e)
	}
	if dispatchCall(mux, dispatchTestBody).Code != 409 {
		t.Fatal("blocked plan")
	}
	if _, e := db.Exec("UPDATE plan_versions SET height=1080"); e != nil {
		t.Fatal(e)
	}
	done := make(chan int, 1)
	go func() { done <- dispatchCall(mux, dispatchTestBody).Code }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("provider not reached")
	}
	assertDispatchLocked(t, mux, "unknown")
	if dispatchCall(mux, dispatchTestBody).Code != 409 {
		t.Fatal("duplicate race")
	}
	close(release)
	if <-done != 204 {
		t.Fatal("not accepted")
	}
	if e := db.Close(); e != nil {
		t.Fatal(e)
	}
	db, mux = setupDispatch(t, file, "")
	assertDispatchLocked(t, mux, "accepted")
	if dispatchCall(mux, dispatchTestBody).Code != 405 {
		t.Fatal("disabled webhook writable")
	}
	if e := db.Close(); e != nil {
		t.Fatal(e)
	}
	db, mux = setupDispatch(t, file, srv.URL)
	if dispatchCall(mux, dispatchTestBody).Code != 409 || calls.Load() != 1 {
		t.Fatal("restart replay")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dispatch", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"accepted"`) || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "synthetic-key") {
		t.Fatal("unsafe audit")
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM candidate_events WHERE action LIKE 'dispatch-%'").Scan(&n); e != nil || n != 2 {
		t.Fatal("audit missing")
	}
}

func TestDispatchUnknown(t *testing.T) {
	for _, status := range []int{307, 503, 204} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/" {
				t.Error("followed redirect")
			}
			w.Header().Set("Location", "/trap")
			w.WriteHeader(status)
		}))
		file := filepath.Join(t.TempDir(), "unknown.sqlite")
		db, mux := setupDispatch(t, file, srv.URL)
		if _, e := db.Exec("UPDATE candidates SET status='approved'"); e != nil {
			t.Fatal(e)
		}
		if status == 204 {
			if _, e := db.Exec(`CREATE TRIGGER fail_dispatch BEFORE INSERT ON candidate_events WHEN NEW.action='dispatch-accepted' BEGIN SELECT RAISE(ABORT,'test'); END`); e != nil {
				t.Fatal(e)
			}
		}
		if dispatchCall(mux, dispatchTestBody).Code != 502 || dispatchCall(mux, dispatchTestBody).Code != 409 || calls.Load() != 1 {
			t.Fatal("uncertain result replayed")
		}
		var state string
		if e := db.QueryRow("SELECT status FROM dispatch_outbox").Scan(&state); e != nil || state != "unknown" {
			t.Fatal("lost uncertainty")
		}
		if e := db.Close(); e != nil {
			t.Fatal(e)
		}
		db, mux = setupDispatch(t, file, "")
		assertDispatchLocked(t, mux, "unknown")
		if e := db.Close(); e != nil {
			t.Fatal(e)
		}
		_, mux = setupDispatch(t, file, srv.URL)
		if dispatchCall(mux, dispatchTestBody).Code != 409 || calls.Load() != 1 {
			t.Fatal("unknown result replayed after restart")
		}
		srv.Close()
	}
}

func TestDispatchGuards(t *testing.T) {
	mux := http.NewServeMux()
	if registerDispatch(mux, nil, "", "") != nil || dispatchCall(mux, dispatchTestBody).Code != 404 {
		t.Fatal("enabled by default")
	}
	for _, url := range []string{"http://example.invalid", "https://example.invalid/?key=test", "https://user@example.invalid/", "file:///tmp"} {
		if registerDispatch(mux, nil, url, "synthetic") == nil {
			t.Fatal("unsafe endpoint")
		}
	}
	_, mux = setupDispatch(t, filepath.Join(t.TempDir(), "guard.sqlite"), "https://example.invalid")
	for _, origin := range []string{"", "https://example.invalid"} {
		r := httptest.NewRequest("POST", "/api/v1/dispatch", strings.NewReader(dispatchTestBody))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("untrusted origin")
		}
	}
}

func assertDispatchLocked(t *testing.T, mux *http.ServeMux, status string) {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dispatch", nil))
	var history []struct {
		ID                       int64
		SourceID, Target, Status string
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history) != 1 || history[0].ID != 1 || history[0].Status != status || history[0].SourceID != "opaque_1" || history[0].Target != "TEST-1.mkv" {
		t.Fatal("missing dispatch history")
	}
	r := httptest.NewRequest("POST", "/api/v1/queue", strings.NewReader(`{"action":"undo","id":1}`))
	r.Header.Set("Origin", "http://127.0.0.1:18096")
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatalf("undo status %d", w.Code)
	}
}

func TestDispatchRejectsEphemeralStore(t *testing.T) {
	for _, file := range []string{"", ":memory:", "file::memory:?cache=shared", "file:demo?mode=memory&cache=shared"} {
		db, e := openStore(file, nil)
		if e != nil {
			t.Fatal(e)
		}
		if registerDispatch(http.NewServeMux(), db, "https://example.invalid", "synthetic") == nil {
			t.Fatal("ephemeral storage accepted")
		}
		mux := http.NewServeMux()
		if e = registerDispatch(mux, db, "", ""); e != nil {
			t.Fatal(e)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/dispatch", nil))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" || dispatchCall(mux, dispatchTestBody).Code != 405 {
			t.Fatal("disabled history")
		}
		db.Close()
	}
}
