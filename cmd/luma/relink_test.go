package main

import (
	"database/sql"
	"errors"
	"testing"
)

func relinkFixture(t *testing.T, meta metadata) (*sql.DB, item, item) {
	t.Helper()
	a := item{ID: identify("Local", "folder", "old"), Source: "Local", Name: "old", details: meta}
	b := item{ID: identify("Local", "folder", "new"), Source: "Local", Name: "new", details: meta}
	db, e := openStore(":memory:", []item{a})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if _, e = db.Exec("UPDATE media SET favorite=1,rating='like',reason='cast',position=5,duration=20,updated=123"); e != nil {
		t.Fatal(e)
	}
	if e = indexLibrary(db, []item{b}); e != nil {
		t.Fatal(e)
	}
	return db, a, b
}

func TestRelinkOwner(t *testing.T) {
	db, a, b := relinkFixture(t, metadata{})
	check := func(id string, want state) {
		t.Helper()
		var s state
		if e := db.QueryRow("SELECT favorite,rating,reason,position,duration,updated FROM media WHERE id=?", id).Scan(&s.Favorite, &s.Rating, &s.Reason, &s.T, &s.D, &s.At); e != nil || s != want {
			t.Fatal(e, s)
		}
	}
	original := state{Favorite: true, Rating: "like", Reason: "cast", T: 5, D: 20, At: 123}
	if e := relinkOwner(db, a.ID, b.ID, false); e != nil {
		t.Fatal(e)
	}
	check(a.ID, original)
	check(b.ID, state{})
	var n int
	if e := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='owner_relinks'").Scan(&n); e != nil || n != 0 {
		t.Fatal(e, n)
	}
	if _, e := db.Exec("CREATE TRIGGER block_clear BEFORE UPDATE ON media WHEN NEW.rating='' BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	if e := relinkOwner(db, a.ID, b.ID, true); e == nil {
		t.Fatal("partial move")
	}
	check(a.ID, original)
	check(b.ID, state{})
	if _, e := db.Exec("DROP TRIGGER block_clear"); e != nil {
		t.Fatal(e)
	}
	if e := relinkOwner(db, a.ID, b.ID, true); e != nil {
		t.Fatal(e)
	}
	check(a.ID, state{})
	check(b.ID, original)
	if e := relinkOwner(db, a.ID, b.ID, true); !errors.Is(e, errRelinkConflict) {
		t.Fatal(e)
	}
	c := item{ID: identify("Local", "folder", "third"), Source: "Local", Name: "third"}
	if e := indexLibrary(db, []item{c}); e != nil {
		t.Fatal(e)
	}
	if e := relinkOwner(db, b.ID, c.ID, true); e != nil {
		t.Fatal(e)
	}
	check(b.ID, state{})
	check(c.ID, original)
	if e := indexLibrary(db, []item{a, b}); e != nil {
		t.Fatal(e)
	}
	for _, dst := range []item{a, b} {
		if e := relinkOwner(db, c.ID, dst.ID, true); !errors.Is(e, errRelinkConflict) {
			t.Fatal(e)
		}
	}
	check(c.ID, original)
}

func TestRelinkSafety(t *testing.T) {
	db, a, b := relinkFixture(t, metadata{})
	reject := func(want error) {
		t.Helper()
		for _, apply := range []bool{false, true} {
			if e := relinkOwner(db, a.ID, b.ID, apply); !errors.Is(e, want) {
				t.Fatalf("got %v want %v", e, want)
			}
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec("UPDATE media SET reason='story' WHERE id=?", b.ID)
	reject(errRelinkConflict)
	exec("UPDATE media SET reason='',source='STRM' WHERE id=?", b.ID)
	reject(errRelinkConflict)
	if e := indexLibrary(db, []item{a, b}); e != nil {
		t.Fatal(e)
	}
	reject(errRelinkConflict)
	if e := indexLibrary(db, []item{b}); e != nil {
		t.Fatal(e)
	}
	exec("CREATE TABLE device_scopes(device INTEGER PRIMARY KEY,ids TEXT NOT NULL); CREATE TABLE guest_state(device INTEGER,id TEXT)")
	for _, id := range []string{a.ID, b.ID} {
		exec("INSERT INTO device_scopes VALUES(1,json_array(?))", id)
		reject(errRelinkGuest)
		exec("DELETE FROM device_scopes")
		exec("INSERT INTO guest_state VALUES(1,?)", id)
		reject(errRelinkGuest)
		exec("DELETE FROM guest_state")
	}
	exec("DELETE FROM media_works WHERE id=?", a.ID)
	if e := relinkOwner(db, a.ID, b.ID, true); e != nil {
		t.Fatal(e)
	}
}

func TestRelinkWork(t *testing.T) {
	m := metadata{Title: "Example", Year: "2001", Plot: "A sufficiently long synthetic plot for a film."}
	db, a, b := relinkFixture(t, m)
	b.details.Title = "Different"
	if e := indexLibrary(db, []item{b}); e != nil {
		t.Fatal(e)
	}
	if e := relinkOwner(db, a.ID, b.ID, true); !errors.Is(e, errRelinkConflict) {
		t.Fatal(e)
	}
	b.details = m
	other := item{ID: identify("Local", "folder", "version"), Source: "Local", Name: "version", details: m}
	if e := indexLibrary(db, []item{b, other}); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec("UPDATE work_favorites SET favorite=1 WHERE work=?", workID(m)); e != nil {
		t.Fatal(e)
	}
	if e := relinkOwner(db, a.ID, b.ID, true); e != nil {
		t.Fatal(e)
	}
	states, e := readStates(db)
	if e != nil || !states[b.ID].Favorite || states[b.ID].Rating != "like" || states[other.ID] != (state{Favorite: true}) {
		t.Fatal(e, states)
	}
}
