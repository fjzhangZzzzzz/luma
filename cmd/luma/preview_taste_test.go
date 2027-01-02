package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewTasteRanking(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "test.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[
 {"code":"TEST-1","actors":["Sample"],"genres":["Comedy"],"height":1080},
 {"code":"TEST-2","actors":["Sample"],"height":1080},
 {"code":"TEST-3","genres":["Comedy"],"height":1080}]`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE candidates SET status='approved' WHERE id=1;
 INSERT INTO dispatch_outbox VALUES(1,'src','TEST-1.mp4','req','accepted',1)`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerRanking(mux, nil, db)
	send := func(admin bool, rating, reason string, version, want int) {
		t.Helper()
		const origin = "http://127.0.0.1:18096"
		body := fmt.Sprintf(`{"id":1,"rating":"%s","reason":"%s","version":%d}`, rating, reason, version)
		r := httptest.NewRequest("POST", origin+"/api/v1/review/taste", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		var h http.Handler = mux
		if admin {
			h = localInsights(h)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	scores := func(private bool) map[int64]float64 {
		rows, err := rankedShortlist(db, nil, nil, private)
		if err != nil || len(rows) != 2 {
			t.Fatalf("ranking %v %d", err, len(rows))
		}
		out := map[int64]float64{}
		for _, r := range rows {
			out[r.ID] = r.Score
		}
		return out
	}
	send(true, "like", "cast", 0, 409)
	if _, err = db.Exec("INSERT INTO preview_decisions VALUES(1,'stage','upgrade',1)"); err != nil {
		t.Fatal(err)
	}
	base := scores(true)
	send(false, "like", "cast", 0, 403)
	send(true, "dislike", "quality", 0, 400)
	send(true, "like", "cast", 0, 204)
	send(true, "dislike", "cast", 0, 409)
	if a := scores(true); a[2] <= base[2] || a[3] != base[3] || scores(false)[2] != base[2] {
		t.Fatalf("cast %v %v", base, a)
	}
	items := []item{{ID: "owned", Name: "TEST-1.mp4"}}
	if err = applyPreviewTaste(db, &items, map[string]state{"owned": {Rating: "dislike"}}); err != nil || len(items) != 1 {
		t.Fatal("duplicate vote")
	}
	send(true, "dislike", "theme", 1, 204)
	if a := scores(true); a[2] != base[2] || a[3] >= base[3] {
		t.Fatalf("genre %v %v", base, a)
	}
	send(true, "", "", 2, 204)
	if a := scores(true); a[2] != base[2] || a[3] != base[3] {
		t.Fatal("undo")
	}
	var decision string
	if err = db.QueryRow("SELECT decision FROM preview_decisions").Scan(&decision); err != nil || decision != "upgrade" {
		t.Fatal("changed file decision")
	}
}
