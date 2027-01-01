package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscoveryRankingInventory(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = registerQueue(http.NewServeMux(), db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[
 {"code":"TEST-1","story":true,"height":480},
 {"code":"TEST-2","height":2160},
 {"code":"TEST-3","height":1080},
 {"code":"TEST-4","height":1080}
 ]`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE candidates SET status='archived' WHERE code='TEST-4'"); err != nil {
		t.Fatal(err)
	}

	shortlist := func() map[int64]shortlistEntry {
		t.Helper()
		rows, err := candidateShortlist(db, nil)
		if err != nil || len(rows) != 3 {
			t.Fatal(rows, err)
		}
		data, err := json.Marshal(rows)
		if err != nil || strings.Contains(string(data), "private_") || strings.Contains(strings.ToLower(string(data)), "sourceid") {
			t.Fatal("unexpected shortlist JSON", string(data), err)
		}
		byID := map[int64]shortlistEntry{}
		for _, row := range rows {
			if row.ID < 1 || row.ID > 3 {
				t.Fatal("unexpected candidate", row)
			}
			byID[row.ID] = row
		}
		if len(byID) != 3 {
			t.Fatal("duplicate candidates", rows)
		}
		return byID
	}
	for _, row := range shortlist() {
		if row.Version != nil {
			t.Fatal("version without inventory", row)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[
 {"code":"TEST-1","sourceId":"private_4k","ext":"mkv","height":2160,"subtitles":false},
 {"code":"TEST-1","sourceId":"private_zh","ext":"mp4","height":1080,"subtitles":true},
 {"code":"TEST-2","sourceId":"private_low","ext":"mp4","height":720,"subtitles":true},
 {"code":"TEST-4","sourceId":"private_archived","ext":"mkv","height":2160,"subtitles":true}
 ]`)
	}))
	defer srv.Close()
	if err = refreshVersions(t.Context(), db, srv.URL+"/versions"); err != nil {
		t.Fatal(err)
	}
	rows := shortlist()
	q := rows[1]
	if v := q.Version; q.Suggestion != "approve" || v == nil || v.Blocked || v.Height != 1080 || !v.Subtitles || v.Reason == "" {
		t.Fatalf("story selection: %s %+v", q.Suggestion, v)
	}
	checkBlocked := func(row shortlistEntry) {
		t.Helper()
		if v := row.Version; row.Suggestion != "review" || v == nil || !v.Blocked || v.Height != 0 || v.Subtitles || v.Reason == "" {
			t.Fatalf("expected blocked review for %d: %s %+v", row.ID, row.Suggestion, v)
		}
	}
	checkBlocked(rows[2])
	checkBlocked(rows[3])
	if plan, err := readPlan(db); err != nil || len(plan) != 0 {
		t.Fatal("unapproved candidates in plan", plan, err)
	}
	if err = refreshVersions(t.Context(), db, srv.URL+"/failed"); err == nil {
		t.Fatal("failed inventory accepted")
	}
	for _, row := range shortlist() {
		checkBlocked(row)
	}
}
