package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewDecision(t *testing.T) {
	file := filepath.Join(t.TempDir(), "preview.sqlite")
	db, mux := setupDispatch(t, file, "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	request := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}}
	if code := reserveDispatch(db, request, rand.Text()); code != 0 {
		t.Fatal(code)
	}
	meta := metadata{Title: "Synthetic", Year: "2020", Plot: "A synthetic work with a long enough plot to group alternate cuts."}
	a := item{ID: identify("Local", "first", request.Target), Name: request.Target, Source: "Local", details: meta}
	alt := item{ID: identify("Local", "second", "other.mp4"), Name: "other.mp4", Source: "Local", details: meta}
	unrelated := item{ID: identify("Local", "third", "TEST-1.mp4"), Name: "TEST-1.mp4", Source: "Local"}
	duplicate := item{ID: identify("Local", "fourth", request.Target), Name: request.Target, Source: "Local"}
	items := []item{a, alt, unrelated}
	scan := func(list []item) {
		t.Helper()
		if err := indexLibrary(db, list); err != nil {
			t.Fatal(err)
		}
	}
	const route = "http://127.0.0.1:18096/api/v1/dispatch"
	history := func(remote, can bool, decision string, version int) {
		t.Helper()
		req := httptest.NewRequest("GET", route, nil)
		req.RemoteAddr = "127.0.0.1:9000"
		if remote {
			req.RemoteAddr = "192.0.2.1:9000"
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var rows []struct {
			ID              int64
			CanDecide       bool
			Decision        string
			DecisionVersion int
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].ID != 1 || rows[0].CanDecide != can || rows[0].Decision != decision || rows[0].DecisionVersion != version {
			t.Fatalf("history %d %+v", w.Code, rows)
		}
	}
	body := func(id, decision string, version int) string {
		return fmt.Sprintf(`{"id":1,"mediaId":%q,"decision":%q,"version":%d,"confirm":true}`, id, decision, version)
	}
	post := func(text string, want int, modify func(*http.Request)) {
		t.Helper()
		r := httptest.NewRequest("POST", route+"/decision", strings.NewReader(text))
		r.RemoteAddr = "127.0.0.1:9000"
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("Content-Type", "application/json")
		if modify != nil {
			modify(r)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("decision returned %d, want %d", w.Code, want)
		}
	}
	exclusions := func(archive bool) {
		t.Helper()
		hidden, err := recommendationExclusions(db, items)
		if err != nil || hidden[a.ID] != archive || hidden[alt.ID] != archive || hidden[unrelated.ID] {
			t.Fatal("wrong exclusion scope", hidden, err)
		}
	}
	archive := body(a.ID, "archive", 0)
	scan(items)
	history(false, false, "", 0)
	post(archive, 409, nil)
	if !acceptDispatch(db, 1) {
		t.Fatal("accept failed")
	}
	scan(nil)
	history(false, false, "", 0)
	post(archive, 409, nil)
	scan(append(items, duplicate))
	history(false, false, "", 0)
	post(archive, 409, nil)
	scan(items)
	history(false, true, "", 0)
	history(true, false, "", 0)
	post(body(unrelated.ID, "archive", 0), 409, nil)
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Host = "example.invalid" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:9000" },
		func(r *http.Request) { r.URL.RawQuery = "other=true" },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Add("Content-Type", "application/json") },
	} {
		post(archive, 403, modify)
	}
	for _, invalid := range []string{strings.Replace(archive, "true", "false", 1), strings.Replace(archive, "archive", "delete", 1), strings.Replace(archive, `"version":0,`, "", 1), strings.Replace(archive, `"version":0`, `"version":null`, 1), archive + "{}"} {
		post(invalid, 400, nil)
	}
	exclusions(false)
	if _, err := db.Exec(`CREATE TRIGGER prevent_preview_audit BEFORE INSERT ON candidate_events WHEN NEW.action='preview-archive' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	post(archive, 500, nil)
	history(false, true, "", 0)
	exclusions(false)
	if _, err := db.Exec("DROP TRIGGER prevent_preview_audit"); err != nil {
		t.Fatal(err)
	}
	post(archive, 204, nil)
	history(false, true, "archive", 1)
	exclusions(true)
	post(archive, 409, nil)
	post(body(a.ID, "archive", 1), 409, nil)
	post(body(a.ID, "keep", 0), 409, nil)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, mux = setupDispatch(t, file, "")
	scan(items)
	history(false, true, "archive", 1)
	exclusions(true)
	post(body(a.ID, "keep", 1), 204, nil)
	history(false, true, "keep", 2)
	exclusions(false)
	post(body(a.ID, "upgrade", 2), 204, nil)
	history(false, true, "upgrade", 3)
	var events string
	if err := db.QueryRow(`SELECT group_concat(action,',') FROM (SELECT action FROM candidate_events WHERE candidate=1 AND action LIKE 'preview-%' ORDER BY seq)`).Scan(&events); err != nil || events != "preview-archive,preview-keep,preview-upgrade" {
		t.Fatal("unexpected audit", events, err)
	}
	var approved int
	if err := db.QueryRow(`SELECT count(*) FROM candidates c JOIN dispatch_outbox d ON d.candidate=c.id WHERE c.status='approved' AND d.status='accepted'`).Scan(&approved); err != nil || approved != 1 {
		t.Fatal("approval or dispatch changed", err)
	}
	scan(nil)
	if status := reserveDispatch(db, request, rand.Text()); status != 409 {
		t.Fatal("second dispatch permitted", status)
	}
}
