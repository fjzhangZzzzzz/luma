package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
)

func TestArchivedBeforeLimit(t *testing.T) {
	items := []item{}
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("f%02d", i)
		items = append(items, item{ID: id, Source: "NFO", Name: fmt.Sprintf("Test_%02d.nfo", i), details: metadata{Actors: []string{"A"}}})
	}
	items[0].details.Title = "Shared"
	items[0].details.Year = "2022"
	items[0].details.Plot = "A story about an early morning ferry."
	items[1].details = items[0].details
	items[2].Name = "Test_000.nfo"
	db, err := openStore(":memory:", items)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := server(items, db)
	exec := func(query string) {
		t.Helper()
		if _, e := db.Exec(query); e != nil {
			t.Fatal(e)
		}
	}
	exec("UPDATE media SET rating='like' WHERE id='f14'")
	exec("INSERT INTO candidates VALUES(1,'TEST-00','',1080,0,0,0,0,'archived')")
	get := func(endpoint string, out any) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/"+endpoint, nil)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(endpoint, w.Code)
		}
	}
	for _, archived := range []bool{true, false, true} {
		var catalog []entry
		var ranks []recommendation
		get("library", &catalog)
		get("recommendations", &ranks)
		if len(catalog) != 15 || len(ranks) != 12 {
			t.Fatal(len(catalog), len(ranks))
		}
		for i, x := range catalog {
			if x.RecommendationExcluded != (archived && i < 2) {
				t.Fatal(i, x.ID)
			}
		}
		if archived && (ranks[0].ID != "f02" || ranks[11].ID != "f13") {
			t.Fatal(ranks)
		}
		if !archived && ranks[0].ID != "f00" {
			t.Fatal(ranks)
		}
		if archived {
			exec("UPDATE candidates SET status='pending'")
		} else {
			exec("UPDATE candidates SET status='archived'")
		}
	}
}
