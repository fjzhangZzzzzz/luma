package main

import "testing"

func TestAcquisitionRescan(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	a := item{ID: "a", Source: "Local", Name: "DEMO-001.mp4"}
	b := a
	b.ID = "b"
	nfo := a
	nfo.Source = "NFO"
	nfo.ID = "c"
	check := func(items []item, want acquisitionMatch) {
		t.Helper()
		if e := indexLibrary(db, items); e != nil {
			t.Fatal(e)
		}
		m, e := acquisitionIndex(db)
		if e != nil || m[a.Name] != want {
			t.Fatal(m, e)
		}
	}
	check([]item{nfo}, acquisitionMatch{})
	check([]item{a, nfo}, acquisitionMatch{MediaID: "a"})
	if _, e = db.Exec("UPDATE media SET rating='like' WHERE id='a'"); e != nil {
		t.Fatal(e)
	}
	check([]item{a, b}, acquisitionMatch{Ambiguous: true})
	check([]item{a}, acquisitionMatch{MediaID: "a", Rating: "like"})
	check(nil, acquisitionMatch{})
}
