package main

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestSidecarMovieIdentity(t *testing.T) {
	const fields = "<title>North</title><year>2020</year><plot>One night above the clouds.</plot>"
	const imdb = `<uniqueid type="imdb">tt1234567</uniqueid>`
	const tmdb = `<uniqueid type="tmdb">12345</uniqueid>`
	parse := func(root, body string) metadata {
		t.Helper()
		var m metadata
		if err := xml.Unmarshal([]byte("<"+root+">"+body+"</"+root+">"), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	film := parse("movie", fields+tmdb+imdb)
	key := workID(film)
	if key == "" || key != workID(parse("movie", imdb)) || key == workID(parse("movie", fields+tmdb)) || workID(parse("movie", tmdb)) == "" {
		t.Fatal("unstable provider priority")
	}
	if raw, e := json.Marshal(film); e != nil || strings.Contains(string(raw), "12345") || strings.Contains(string(raw), "XMLName") {
		t.Fatalf("identifier disclosure: %s", raw)
	}
	for _, m := range []metadata{parse("episodedetails", fields+imdb), parse("movie", fields+imdb+strings.Replace(imdb, "123", "234", 1)), parse("movie", fields+strings.Replace(tmdb, "12345", "invalid", 1))} {
		if workID(m) != "" {
			t.Fatal("ambiguous identity")
		}
	}
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	write := func(stem, body string) {
		t.Helper()
		for ext, data := range map[string]string{".mkv": "test", ".nfo": "<movie>" + body + "</movie>"} {
			if err := os.WriteFile(filepath.Join(dir, stem+ext), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	scan := func() []item {
		t.Helper()
		items, err := local(root, true)
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	write("a", fields)
	before := scan()
	db, e := openStore(filepath.Join(t.TempDir(), "state.sqlite"), before)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("UPDATE work_favorites SET favorite=1; UPDATE media SET position=42,rating='like'"); e != nil {
		t.Fatal(e)
	}
	check := func(items []item) {
		t.Helper()
		if err := indexLibrary(db, items); err != nil {
			t.Fatal(err)
		}
		states, err := readStates(db)
		if err != nil || len(states) != len(items) {
			t.Fatal(states, err)
		}
		for _, x := range items {
			s := states[x.ID]
			if !s.Favorite || x.ID != before[0].ID && (s.T != 0 || s.Rating != "") {
				t.Fatal(x.Name, s)
			}
		}
	}
	write("a", fields+imdb)
	write("b", "<title>Another cut</title>"+imdb)
	check(scan())
	for _, ext := range []string{".mkv", ".nfo"} {
		if err := os.Rename(filepath.Join(dir, "a"+ext), filepath.Join(dir, "c"+ext)); err != nil {
			t.Fatal(err)
		}
	}
	write("c", "<title>Renamed</title>"+imdb)
	check(scan())
}

func TestSplitSynopsisDoesNotSpreadFavorite(t *testing.T) {
	m := metadata{XMLName: xml.Name{Local: "movie"}, Title: "Clouds", Year: "2020", Plot: "One night above the clouds."}
	items := []item{{ID: "a", details: m}, {ID: "b", details: m}}
	db, e := openStore(filepath.Join(t.TempDir(), "test.sqlite"), items)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	// The old per-file favorite predates shared favorites and may be stale.
	if _, e = db.Exec("UPDATE media SET favorite=1 WHERE id='a'; UPDATE work_favorites SET favorite=1"); e != nil {
		t.Fatal(e)
	}
	for i, id := range []string{"123", "456"} {
		items[i].details.Identifiers = []nfoIdentifier{{Provider: "tmdb", Value: id}}
	}
	if e = indexLibrary(db, items); e != nil {
		t.Fatal(e)
	}
	states, e := readStates(db)
	if e != nil || len(states) != 2 || states["a"].Favorite || states["b"].Favorite {
		t.Fatal(states, e)
	}
}
