package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogAssociation(t *testing.T) {
	dir := t.TempDir()
	id := identify("STRM", "test", "a")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("catalog.json", fmt.Sprintf(`[{"id":"%s","title":"Example","series":"Orbit","season":2,"episode":4,"year":2024,"plot":"Story","actors":["A"],"genres":["Drama"]}]`, id))
	write(id+"-poster.jpg", "\xff\xd8\xffposter")
	write(id+"-backdrop.jpg", "\xff\xd8\xffbackdrop")
	x := item{ID: id, Name: "same.strm", Source: "STRM", open: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }}
	items := []item{x, {ID: identify("STRM", "test", "b"), Name: x.Name, Source: "STRM"}, {ID: id, Source: "Local"}}
	if err := enrichCatalog(items, dir); err != nil {
		t.Fatal(err)
	}
	if items[0].details.Series != "Orbit" || items[0].details.Season != 2 || items[0].details.Episode != 4 {
		t.Fatal("episode association")
	}
	if items[1].details.Title != "" || items[2].details.Title != "" {
		t.Fatal("nonmatching item changed")
	}
	api := server(items[:1], nil)
	get := func(route string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096"+route, nil))
		if w.Code != want {
			t.Fatalf("%s status %d", route, w.Code)
		}
		return w.Body.String()
	}
	body := get("/api/v1/library", 200)
	for _, token := range []string{"Example", "2024", "Story", "Drama", "\"A\"", "same.strm", "/poster/" + id, "/backdrop/" + id} {
		if !strings.Contains(body, token) {
			t.Fatalf("missing %s", token)
		}
	}
	get("/api/v1/media/"+id, 204)
	for _, kind := range []string{"poster", "backdrop"} {
		if got := get("/api/v1/"+kind+"/"+id, 200); got != "\xff\xd8\xff"+kind {
			t.Fatal("wrong artwork")
		}
	}
	write(id+"-poster.jpg", "<html>")
	get("/api/v1/poster/"+id, 404)
	if err := os.Truncate(filepath.Join(dir, id+"-backdrop.jpg"), (8<<20)+1); err != nil {
		t.Fatal(err)
	}
	get("/api/v1/backdrop/"+id, 404)
}

func TestCatalogRejectsInvalidSnapshot(t *testing.T) {
	dir := t.TempDir()
	id := identify("STRM", "test", "a")
	row := fmt.Sprintf(`{"id":"%s","title":"bad"}`, id)
	items := []item{{ID: id, Source: "STRM"}}
	name := filepath.Join(dir, "catalog.json")
	for _, raw := range []string{"null", "{}", "[] []", "[" + row + "," + row + "]", `[{"id":"../escape"}]`, fmt.Sprintf(`[{"id":"%s","poster":"../x"}]`, id)} {
		if err := os.WriteFile(name, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if enrichCatalog(items, dir) == nil || items[0].details.Title != "" {
			t.Fatal("accepted invalid snapshot")
		}
	}
	if err := os.Truncate(name, catalogLimit+1); err != nil {
		t.Fatal(err)
	}
	if enrichCatalog(items, dir) == nil {
		t.Fatal("oversized snapshot")
	}
}

func TestCatalogMovieKeys(t *testing.T) {
	const key = "60bcb332441f03332b77c762a4748c1ae7cc12d4246e51afb4563eafcf44214b"
	dir := t.TempDir()
	id := strings.Repeat("a", 64)
	items := []item{{ID: id, Source: "STRM"}}
	read := func(fields string) error {
		t.Helper()
		body := fmt.Sprintf(`[{"id":"%s","title":"Film",%s}]`, id, fields)
		if err := os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return enrichCatalog(items, dir)
	}
	valid := `"movieKeys":{"imdb":"` + key + `"}`
	for _, bad := range []string{`"season":1,` + valid, `"series":"Show",` + valid, `"movieKeys":{"imdb":"bad"}`, strings.Replace(valid, "imdb", "other", 1)} {
		if read(bad) == nil || items[0].details.Title != "" {
			t.Fatal("invalid or partial import")
		}
	}
	if err := read(valid); err != nil {
		t.Fatal(err)
	}
	m := items[0].details
	if workID(m) != key {
		t.Fatal("missing movie identity")
	}
	m.Identifiers = []nfoIdentifier{{Provider: "imdb", Value: "tt1234567"}}
	if workID(m) != key {
		t.Fatal("incompatible NFO key")
	}
	m.Identifiers[0].Value = "tt1234568"
	if workID(m) != "" {
		t.Fatal("conflicting sidecar accepted")
	}
}

func TestPrivateCatalogScopeAndLearning(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, privateFolder)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id := identify("OpenList", "test", "one.mp4")
	data := fmt.Sprintf(`{"id":"%s","title":"One","year":2024,"actors":["A"],"genres":["Drama"],"ratings":[{"source":"Example","score":8.5,"votes":9}]}`, id)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("[" + data + "]")
	items := []item{{ID: id, Source: "OpenList"}, {ID: id, Source: "Local"}, {ID: "other", Source: "OpenList", details: metadata{Actors: []string{"A"}}}}
	if privateCloudCatalog(items, parent) == nil || enrichCatalog(items, dir) == nil {
		t.Fatal("scope")
	}
	if err := privateCloudCatalog(items, dir); err != nil {
		t.Fatal(err)
	}
	m := items[0].details
	if m.Year != "2024" || m.Title != "One" || len(m.PrivateRatings) != 1 || m.PrivateCode != "" || items[1].details.Title != "" || items[2].details.Title != "" {
		t.Fatal("overlay")
	}
	rank := rankLibrary([]item{items[0], items[2]})
	states := map[string]state{id: {Rating: "like", Reason: "cast"}, "other": {}}
	picks := rank(states)
	if len(picks) != 1 || picks[0].Score <= 0 {
		t.Fatal("cast feedback")
	}
	states[id] = state{Rating: "dislike", Reason: "subtitles"}
	for _, r := range rank(states) {
		if r.Score < 0 {
			t.Fatal("technical complaint affected cast")
		}
	}
	write("[" + data + "," + data + "]")
	items[0].details.Title = "Keep"
	if privateCloudCatalog(items, dir) == nil || items[0].details.Title != "Keep" {
		t.Fatal("partial mutation")
	}
}
