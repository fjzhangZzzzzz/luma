package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const sampleCandidateNFO = `<movie>
 <actor><name>A &amp; B</name></actor><actor><name>C</name></actor>
 <genre>Drama</genre><genre>Space</genre><plot>Orbit</plot>
 <ratings>
  <rating name="Panel"><value>9</value><votes>80</votes></rating>
  <rating name="Survey" max="5"><value>4</value><votes>50</votes></rating>
 </ratings>
</movie>`

func TestParseCandidateNFO(t *testing.T) {
	got, err := parseCandidateNFO([]byte(sampleCandidateNFO))
	panel, survey := 80, 50
	want := candidateFeatures{Actors: []string{"A & B", "C"}, Genres: []string{"Drama", "Space"}, Plot: "Orbit",
		Ratings: candidateRatings{{"Panel", 9, &panel}, {"Survey", 8, &survey}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, raw := range []string{
		"<movie>", "<tvshow/>",
		`<movie><ratings><rating name="Panel" max="0"><value>1</value></rating></ratings></movie>`,
		`<movie><ratings><rating name="Panel" max="5"><value>6</value></rating></ratings></movie>`,
		`<movie><ratings><rating name="Panel"><value>9</value><votes>-1</votes></rating></ratings></movie>`,
	} {
		if _, err := parseCandidateNFO([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestImportCandidateNFO(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err := importFeed(db, []byte(`[
 {"code":"NF-1","plot":"Original","ratings":[{"source":"panel","score":2,"votes":1}]},
 {"code":"NF-2","ratings":[{"source":"Survey","score":9,"votes":60}]},
 {"code":"NF-3"},{"code":"NF-4"},{"code":"NF-5"}
 ]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE candidates SET status='approved' WHERE code='NF-3'"); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	write := func(code, raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, code+".nfo"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("NF-1", sampleCandidateNFO)
	write("NF-2", sampleCandidateNFO)
	write("NF-3", "<broken>")
	write("NF-6", sampleCandidateNFO)
	write("NF-5", "<broken>")
	checkCount := func(query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s got %d want %d: %v", query, n, want, err)
		}
	}
	rule := ratingRule{"Survey", 8, 50}
	if err := importCandidateNFO(db, root, rule); err == nil {
		t.Fatal("accepted malformed pending NFO")
	}
	checkCount("SELECT count(*) FROM candidate_features WHERE json_extract(features,'$.actors') IS NOT NULL", 0)
	checkCount("SELECT count(*) FROM candidates WHERE qualified=1", 0)
	write("NF-5", "<movie><genre>Drama</genre></movie>")
	for i := 0; i < 2; i++ {
		if err := importCandidateNFO(db, root, rule); err != nil {
			t.Fatal(err)
		}
	}
	checkCount("SELECT count(*) FROM candidates", 5)
	checkCount("SELECT count(*) FROM candidates WHERE qualified=1", 1)
	checkCount("SELECT count(*) FROM candidates WHERE code='NF-1' AND status='pending' AND qualified=1", 1)
	checkCount("SELECT count(*) FROM candidate_events WHERE action='rating-qualified'", 1)
	checkCount("SELECT count(*) FROM candidates LEFT JOIN candidate_features ON candidate=id WHERE code='NF-3' AND status='approved' AND features IS NULL", 1)
	checkCount("SELECT count(*) FROM candidates JOIN candidate_features ON candidate=id WHERE code='NF-5' AND json_extract(features,'$.genres[0]')='Drama'", 1)
	var raw string
	if err := db.QueryRow("SELECT features FROM candidates JOIN candidate_features ON candidate=id WHERE code='NF-1'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var got candidateFeatures
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	panel, survey := 1, 50
	if got.Plot != "Original" || !reflect.DeepEqual(got.Actors, []string{"A & B", "C"}) || !reflect.DeepEqual(got.Ratings, candidateRatings{{"panel", 2, &panel}, {"Survey", 8, &survey}}) {
		t.Fatalf("unexpected merge: %s", raw)
	}
}
