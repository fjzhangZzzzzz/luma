package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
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
