package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRankingScope(t *testing.T) {
	items := []item{
		{ID: "seed", details: metadata{Actors: []string{" A ", "A"}, Genres: []string{"theme"}, Plot: "The ＯＲＢＩＴ orbit"}},
		{ID: "cast", details: metadata{Actors: []string{"A"}}},
		{ID: "theme", details: metadata{Genres: []string{"theme"}}},
		{ID: "plot", details: metadata{Plot: "orbit"}},
	}
	rank := rankLibrary(items)
	for _, tc := range []struct {
		reason   string
		favorite bool
		want     map[string]float64
	}{
		{"", false, map[string]float64{"cast": 2, "theme": 1}},
		{"cast", false, map[string]float64{"cast": 2}},
		{"theme", false, map[string]float64{"theme": 1}},
		{"story", false, map[string]float64{"plot": 1}},
		{"quality", false, nil}, {"subtitles", false, nil}, {"duplicate", false, nil},
		{"quality", true, map[string]float64{"cast": 4, "theme": 2}},
	} {
		states := map[string]state{"seed": {Rating: "like", Reason: tc.reason, Favorite: tc.favorite}, "cast": {}, "theme": {}, "plot": {}}
		got := rank(states)
		if len(got) != len(tc.want) {
			t.Fatalf("%s %v", tc.reason, got)
		}
		for _, x := range got {
			if x.Score != tc.want[x.ID] || len(x.Why) != 1 {
				t.Fatal(x)
			}
		}
		if !tc.favorite {
			states["seed"] = state{Rating: "dislike", Reason: tc.reason}
			if len(rank(states)) != 0 {
				t.Fatal("negative feedback recommended")
			}
		}
	}
}

func TestRankingStory(t *testing.T) {
	items := []item{
		{ID: "positive", details: metadata{Plot: "太空救援，太空救援"}},
		{ID: "other", details: metadata{Plot: "太空救援"}},
		{ID: "same", details: metadata{Plot: "太空救援"}},
		{ID: "part", details: metadata{Plot: "救援"}},
	}
	rank := rankLibrary(items)
	states := map[string]state{"positive": {Reason: "story", Rating: "like"}, "other": {Reason: "quality", Rating: "dislike"}, "same": {}, "part": {}}
	rows := rank(states)
	if len(rows) != 2 || rows[0].ID != "same" || math.Abs(rows[0].Score-1) > 1e-12 || rows[1].Score <= 0 || rows[1].Score >= 1 || rows[1].Why[0] != "剧情相似 · 救援" {
		t.Fatal(rows)
	}
	states["other"] = state{Reason: "story", Rating: "dislike"}
	if len(rank(states)) != 0 {
		t.Fatal("opposing votes did not cancel")
	}
}

func TestRankingSeriesAndLimit(t *testing.T) {
	items := []item{{ID: "seed", details: metadata{Genres: []string{"rare", "common"}}}}
	states := map[string]state{"seed": {Favorite: true}}
	for i := 20; i >= 1; i-- {
		id := fmt.Sprintf("episode-%02d", i)
		items = append(items, item{ID: id, details: metadata{Series: " Pilot ", Episode: i, Genres: []string{"rare"}}})
		states[id] = state{}
	}
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("movie-%02d", i)
		items = append(items, item{ID: id, details: metadata{Genres: []string{"common"}}})
		states[id] = state{}
	}
	rows := rankLibrary(items)(states)
	if len(rows) != 12 || rows[0].ID != "episode-01" || math.Abs(rows[0].Score-2/math.Sqrt(20)) > 1e-12 {
		t.Fatal(rows)
	}
	for i, row := range rows[1:] {
		if row.ID != fmt.Sprintf("movie-%02d", i) {
			t.Fatal(row)
		}
	}
}

func TestRankingAPI(t *testing.T) {
	items := []item{{ID: "a", details: metadata{Actors: []string{"A"}}}, {ID: "b", details: metadata{Actors: []string{"A"}}}}
	db, e := openStore(":memory:", items)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	mux := http.NewServeMux()
	if err := initQueue(db); err != nil {
		t.Fatal(err)
	}
	registerRanking(mux, items, db)
	p, e := loadPairing(db)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.Sum256([]byte("test-ranking"))
	if _, e = db.Exec("INSERT INTO linked_devices(digest,expires) VALUES(?,?)", digest[:], time.Now().Add(time.Hour).Unix()); e != nil {
		t.Fatal(e)
	}
	backend := p.device(mux)
	fetch := func(method string) []recommendation {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/recommendations", nil)
		r.Host = "127.0.0.1:18097"
		r.Header.Set("Authorization", "Bearer test-ranking")
		w := httptest.NewRecorder()
		backend.ServeHTTP(w, r)
		if method != "GET" {
			if w.Code != 403 || deviceRoute(r) {
				t.Fatal("non-GET exposed")
			}
			return nil
		}
		var rows []recommendation
		if !deviceRoute(r) || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || rows == nil {
			t.Fatal("bad recommendation API")
		}
		return rows
	}
	fetch("POST")
	fetch("HEAD")
	if len(fetch("GET")) != 0 {
		t.Fatal("cold start")
	}
	if _, e = db.Exec("UPDATE media SET favorite=1 WHERE id='a'"); e != nil {
		t.Fatal(e)
	}
	if rows := fetch("GET"); len(rows) != 1 || rows[0].ID != "b" || rows[0].Score != 4 || rows[0].Why[0] != "演员 · A" {
		t.Fatal(rows)
	}
	if _, e = db.Exec("UPDATE media SET rating='like' WHERE id='b'"); e != nil {
		t.Fatal(e)
	}
	if len(fetch("GET")) != 0 {
		t.Fatal("already rated")
	}
}

func TestCandidateShortlist(t *testing.T) {
	file := filepath.Join(t.TempDir(), "private.sqlite")
	items := []item{{ID: "seed", details: metadata{Actors: []string{"A"}, Genres: []string{"Mystery"}, Plot: "星际探索"}}}
	db, e := openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close() }()
	var mux *http.ServeMux
	register := func() {
		mux = http.NewServeMux()
		if e = registerQueue(mux, db); e != nil {
			t.Fatal(e)
		}
		registerRanking(mux, items, db)
	}
	register()
	post := func(body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/v1/queue", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
	}
	post(`{"action":"add","code":"C-1","height":1080}`, 204)
	post(`{"action":"add","code":"G-2","height":1080,"genres":["Mystery"]}`, 204)
	if e = importFeed(db, []byte(`[
 {"code":"c_1","actors":["A","A"]},
 {"code":"P-3","height":1080,"plot":"星际探索"},
 {"code":"L-4","height":480,"actors":["A"]},
 {"code":"Q-5","height":720,"qualified":true},
 {"code":"U-6"},
 {"code":"R-7","height":1080}
 ]`)); e != nil {
		t.Fatal(e)
	}
	post(`{"action":"archive","id":7}`, 204)
	post(`{"action":"approve","id":7,"actors":["A"]}`, 400)
	if e = importFeed(db, []byte(`[{"code":"C-1","actors":["B"]},{"code":"R-7","actors":["A"]}]`)); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	register()
	query := func(rating, reason string) []shortlistEntry {
		t.Helper()
		if _, e = db.Exec("UPDATE media SET rating=?,reason=? WHERE id='seed'", rating, reason); e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("GET", "/api/v1/shortlist", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var picks []shortlistEntry
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &picks) != nil || len(picks) != 6 {
			t.Fatalf("shortlist failed %d %s", w.Code, w.Body)
		}
		if picks[4].ID != 6 || picks[4].Suggestion != "review" || picks[5].ID != 4 || picks[5].Suggestion != "archive" {
			t.Fatal("preference overrode quality screening")
		}
		return picks
	}
	for _, tc := range []struct {
		reason string
		id     int64
		why    string
	}{{"cast", 1, "演员 · A"}, {"theme", 2, "题材 · Mystery"}, {"story", 3, "剧情相似 · "}} {
		rows := query("like", tc.reason)
		if rows[0].ID != tc.id || rows[0].Score <= 0 || len(rows[0].Why) != 1 || !strings.HasPrefix(rows[0].Why[0], tc.why) || rows[1].Score != 0 {
			t.Fatal(rows)
		}
		rows = query("dislike", tc.reason)
		if rows[3].ID != tc.id || rows[3].Score >= 0 || !strings.Contains(strings.Join(rows[3].Why, ","), "不喜欢") {
			t.Fatal(rows)
		}
	}
	for _, reason := range []string{"quality", "subtitles", "duplicate"} {
		for _, row := range query("dislike", reason) {
			if row.Score != 0 || len(row.Why) != 0 {
				t.Fatal("technical complaint affected taste")
			}
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/shortlist", nil)
	r := req.WithContext(context.WithValue(req.Context(), guestKey{}, guestAccess{Device: 1}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 403 || deviceRoute(req) {
		t.Fatal("guest exposed")
	}
	var count int
	if e = db.QueryRow("SELECT count(*) FROM candidate_features").Scan(&count); e != nil || count != 4 {
		t.Fatal("unexpected candidate metadata")
	}
	if e = db.QueryRow("SELECT count(*) FROM dispatch_outbox").Scan(&count); e != nil || count != 0 {
		t.Fatal("ranking created dispatch")
	}
}

func TestPrivateReviewSummary(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "private.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[{"code":"TEST-8","actors":["Sample"],"genres":["Mystery"],"plot":"Private synopsis","ratings":[{"source":"Alpha","score":8,"votes":20}]}]`)); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerRanking(mux, nil, db)
	local := localInsights(mux)
	for _, tc := range []struct {
		h       http.Handler
		addr    string
		private bool
	}{{mux, "127.0.0.1:99", false}, {local, "192.0.2.1:99", false}, {local, "127.0.0.1:99", true}} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/shortlist", nil)
		r.RemoteAddr = tc.addr
		w := httptest.NewRecorder()
		tc.h.ServeHTTP(w, r)
		var rows []shortlistEntry
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || strings.Contains(w.Body.String(), "Private synopsis") {
			t.Fatal("unexpected response", w.Code)
		}
		summary := rows[0].Summary
		if (summary != nil) != tc.private {
			t.Fatal("summary scope")
		}
		if tc.private && (len(summary.Actors) != 1 || len(summary.Genres) != 1 || len(summary.Ratings) != 1 || summary.Ratings[0].Votes == nil || *summary.Ratings[0].Votes != 20) {
			t.Fatal("missing summary fields")
		}
	}
}

func TestIgnoreFormatLabels(t *testing.T) {
	labels := []string{"HD", " 4K ", "単体作品", "中文字幕", "独占配信"}
	items := []item{{ID: "seed", details: metadata{Genres: append(labels, "故事")}}, {ID: "other", details: metadata{Genres: labels}}, {ID: "match", details: metadata{Genres: []string{"故事"}}}}
	got := rankLibrary(items)(map[string]state{"seed": {Rating: "like"}, "other": {}, "match": {}})
	if len(got) != 1 || got[0].ID != "match" || got[0].Score != 1 {
		t.Fatal(got)
	}
	rows := []shortlistEntry{{ID: 1, Summary: &reviewSummary{Genres: labels}}, {ID: 2, Summary: &reviewSummary{Genres: labels}}}
	applyCandidateInterests(rows, map[int64]candidateInterest{1: {Choice: "want"}})
	if rows[1].Score != 0 {
		t.Fatal("格式标签影响想看推荐")
	}
}

func TestPrivateCommonThemeNeedsReason(t *testing.T) {
	items := make([]item, 20)
	states := map[string]state{}
	for i := range items {
		id := string(rune('a' + i))
		items[i] = item{ID: id, details: metadata{PrivateCode: id, Genres: []string{"常见题材"}}}
		states[id] = state{}
	}
	rank := rankLibrary(items)
	states["a"] = state{Rating: "like"}
	if len(rank(states)) != 0 {
		t.Fatal("泛化到全库")
	}
	states["a"] = state{Rating: "like", Reason: "theme"}
	got := rank(states)
	for _, v := range got {
		if v.Score <= 0 || len(v.Why) != 1 || v.Why[0] != "题材 · 常见题材" {
			t.Fatal(v)
		}
	}
	if len(got) != 12 {
		t.Fatal("明确题材评价未生效")
	}
}
