package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewActorPrivacyAndRanking(t *testing.T) {
	file := filepath.Join(t.TempDir(), "review.sqlite")
	db, err := openStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	if err := initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err := importFeed(db, []byte(`[
 {"code":"S-1","title":"Test title","height":1080,"actors":["A","B"]},
 {"code":"S-2","height":1080,"ratings":[{"source":"Example","score":8,"votes":100}]},
 {"code":"S-3","height":1080,"ratings":[{"source":"Example","score":10,"votes":1}]},
 {"code":"S-4","height":480,"actors":["A"]}
 ]`)); err != nil {
		t.Fatal(err)
	}
	const origin = "http://127.0.0.1:18096"
	call := func(private bool, path, body string, want int) string {
		t.Helper()
		mux := http.NewServeMux()
		registerRanking(mux, nil, db)
		var h http.Handler = mux
		if private {
			h = localInsights(mux)
		}
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, origin+"/api/v1/"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:9000"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %d", path, w.Code)
		}
		return w.Body.String()
	}
	const actors = "review/actors"
	const prefs = `{"actors":[" a ","B"],"version":0}`
	call(false, actors, "", 403)
	call(false, actors, prefs, 403)
	call(true, actors, `{"actors":["a","A"],"version":0}`, 400)
	call(true, actors, prefs, 204)
	call(true, actors, prefs, 409)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call(true, actors, "", 200), `"version":1`) {
		t.Fatal("lost preference")
	}
	rank := func(private bool) []shortlistEntry {
		var list []shortlistEntry
		if json.Unmarshal([]byte(call(private, "shortlist", "", 200)), &list) != nil || len(list) != 4 {
			t.Fatal("bad shortlist")
		}
		return list
	}
	p := rank(true)
	if p[0].Summary == nil || p[0].Summary.Code != "S-1" || p[0].Summary.Title != "Test title" || p[0].Summary.Height != 1080 {
		t.Fatal("missing candidate card data")
	}
	for _, v := range rank(false) {
		if v.Summary != nil {
			t.Fatal("private card data escaped review")
		}
	}
	if p[0].ID != 1 || p[0].Score != 2 || len(p[0].Why) != 1 || p[3].ID != 4 || p[3].Suggestion != "archive" {
		t.Fatal(p)
	}
	noBoost := func(list []shortlistEntry) {
		if list[0].ID != 2 || list[1].ID != 3 || list[2].ID != 1 || list[2].Score != 0 || len(list[2].Why) != 0 {
			t.Fatal(list)
		}
	}
	noBoost(rank(false))
	call(true, actors, `{"actors":[],"version":1}`, 204)
	noBoost(rank(true))
}

func TestReceiverVersionSnapshot(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	dir := t.TempDir()
	stage, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	cfg := filepath.Join(t.TempDir(), "config.json")
	row := `{"target":"TEST-1.mp4","sourceId":"one","url":"https://media.example/file","bytes":6,"sha256":"` + strings.Repeat("a", 64) + `","height":2160,"subtitles":true}`
	load := func(s string) (*receiver, error) {
		if err := os.WriteFile(cfg, []byte("["+s+"]"), 0600); err != nil {
			t.Fatal(err)
		}
		return newReceiver(cfg, stage, 100)
	}
	if _, err := load(strings.Replace(row, `,"subtitles":true`, "", 1)); err == nil {
		t.Fatal("partial version")
	}
	x, err := load(row)
	if err != nil {
		t.Fatal(err)
	}
	if err = receiverVersions(db, x); err != nil {
		t.Fatal(err)
	}
	picks, err := candidateShortlist(db, nil)
	if err != nil || len(picks) != 1 || picks[0].Version == nil || picks[0].Version.Height != 2160 || !picks[0].Version.Subtitles {
		t.Fatal(picks, err)
	}
	if _, err = db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	plan, err := readPlan(db)
	if err != nil || len(plan) != 1 || plan[0].Revision == "" || plan[0].SourceID != "one" {
		t.Fatal(plan, err)
	}
	old := plan[0]
	if err = receiverVersions(db, x); err != nil {
		t.Fatal(err)
	}
	if code := reserveDispatch(db, dispatchRequest{ID: 1, Revision: old.Revision, Confirm: true, dispatchPayload: dispatchPayload{SourceID: old.SourceID, Target: old.Target}}, "test"); code != 409 {
		t.Fatal("stale revision", code)
	}
}

func TestLocalDiscoveryRefresh(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	dir := t.TempDir()
	refresh := func(data string) error {
		if err := os.WriteFile(filepath.Join(dir, "inventory.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return refreshLocalVersions(db, dir)
	}
	const sample = `[{"code":"TEST-1","sourceId":"source","ext":"mp4","height":1080,"subtitles":false}]`
	if err := refresh(sample); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	plan := func() planEntry {
		p, err := readPlan(db)
		if err != nil || len(p) != 1 {
			t.Fatal(p, err)
		}
		return p[0]
	}
	before := plan()
	if before.Blocked || before.Revision == "" {
		t.Fatal(before)
	}
	if refresh("[") == nil || !plan().Blocked {
		t.Fatal("invalid local snapshot stayed actionable")
	}
	if refresh(sample) != nil || plan().Revision == before.Revision {
		t.Fatal("snapshot revision reused")
	}
	if refresh("[]") != nil || !plan().Blocked {
		t.Fatal("deleted version stayed actionable")
	}
}
