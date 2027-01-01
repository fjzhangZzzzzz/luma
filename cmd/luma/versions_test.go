package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionState(t *testing.T) {
	file := filepath.Join(t.TempDir(), "library.sqlite")
	m := metadata{Title: "Sun", Year: "2024", Plot: "A morning at the mountain observatory."}
	a, b := item{ID: "a", details: m}, item{ID: "b", details: m}
	db, e := openStore(file, []item{{ID: "b"}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE media SET favorite=1 WHERE id='b'"); e != nil {
		t.Fatal(e)
	}
	if e = indexLibrary(db, []item{a, b}); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	stateAPI(mux, db)
	put := func(body string) {
		r := httptest.NewRequest("POST", "/api/v1/state", strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	put(`{"action":"progress","id":"b","t":50,"d":80}`)
	put(`{"action":"rating","id":"b","rating":"dislike","reason":"quality"}`)
	s, e := readStates(db)
	if e != nil || !s["a"].Favorite || s["a"].T != 0 || s["b"].T != 50 || s["a"].Rating != "" {
		t.Fatal(s, e)
	}
	put(`{"action":"favorite","id":"a","favorite":false}`)
	s, e = readStates(db)
	if e != nil || s["b"].Favorite {
		t.Fatal(s, e)
	}
	put(`{"action":"favorite","id":"b","favorite":true}`)
	db.Close()
	a.ID = "renamed"
	db, e = openStore(file, []item{a})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s, e = readStates(db)
	if e != nil || !s[a.ID].Favorite || s[a.ID].T != 0 || len(s) != 1 {
		t.Fatal(s, e)
	}
}
func TestVersionRanking(t *testing.T) {
	m := metadata{Title: "Sun", Year: "2024", Plot: "A morning at the mountain observatory.", Actors: []string{"A"}}
	a, b := item{ID: "a", details: m}, item{ID: "b", details: m}
	c := item{ID: "c", details: m}
	c.details.Title = "Moon"
	s := map[string]state{"a": {Rating: "like"}, "b": {Rating: "like"}, "c": {}}
	want := groupRanking([]item{a, c})(s)
	rank := groupRanking([]item{a, b, c})
	got := rank(s)
	if len(got) != 1 || len(want) != 1 || got[0].ID != "c" || got[0].Score != want[0].Score {
		t.Fatal(got, want)
	}
	s["b"] = state{Rating: "dislike"}
	if len(rank(s)) != 0 {
		t.Fatal("conflicting votes")
	}
	s["b"] = state{Rating: "dislike", Reason: "quality"}
	if len(rank(s)) != 1 {
		t.Fatal("technical complaint affected taste")
	}
	s["a"] = state{}
	s["b"] = state{}
	s["c"] = state{Rating: "like"}
	if len(rank(s)) != 1 {
		t.Fatal("duplicate suggestions")
	}
	translated := m
	translated.OriginalPlot = m.Plot
	translated.Plot = "translation"
	if workID(m) == "" || workID(m) != workID(translated) {
		t.Fatal("translation changed identity")
	}
	for _, v := range []metadata{{Title: m.Title, Year: m.Year}, {Title: m.Title, Plot: m.Plot}, {Title: m.Title, Year: m.Year, Plot: m.Plot, Episode: 1}} {
		if workID(v) != "" {
			t.Fatal("ambiguous match")
		}
	}
}
