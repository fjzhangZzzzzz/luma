package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeedbackImpact(t *testing.T) {
	items := []item{
		{ID: "target", details: metadata{PrivateCode: "TEST-101", Actors: []string{"Sample"}, Genres: []string{"Theme"}}},
		{ID: "rated", details: metadata{PrivateCode: "TEST-102", Actors: []string{"Sample"}}},
	}
	db, err := openScopedStore(":memory:", items, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[
 {"code":"TEST-101","actors":["Sample"]},
 {"code":"TEST-102","actors":["Sample"]},
 {"code":"TEST-103","actors":["Sample"]},
 {"code":"TEST-104","actors":["Sample"]},
 {"code":"TEST-105","actors":["Sample"]},
 {"code":"TEST-106","actors":["Sample"]},
 {"code":"TEST-107","actors":["Sample"]},
 {"code":"TEST-108","genres":["Theme"]}
 ]`)); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, e := db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	exec(`UPDATE media SET rating='like',reason='cast',favorite=1 WHERE id='target';
 UPDATE media SET rating='dislike',reason='cast' WHERE id='rated';
 INSERT INTO candidate_interest(candidate,choice,version) VALUES(3,'skip',1),(4,'want',1)`)
	mux := http.NewServeMux()
	registerRanking(mux, items, db)
	local := localInsights(mux)
	request := func(h http.Handler, id, addr string, guest bool, want string) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/feedback-impact/"+id, nil)
		r.RemoteAddr = addr
		if guest {
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, guestAccess{Device: 1}))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if deviceRoute(r) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("device or cache exposure")
		}
		if want == "" {
			if w.Code != 404 || w.Body.Len() != 0 {
				t.Fatal("unauthorized impact")
			}
		} else if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("impact %d %s", w.Code, w.Body.String())
		}
	}
	const loop = "127.0.0.1:1234"
	request(mux, "target", loop, false, "")
	request(local, "target", "192.0.2.1:1234", false, "")
	request(local, "target", loop, true, "")
	request(local, "unknown", loop, false, "")
	check := func(want string) {
		t.Helper()
		before, e := readStates(db)
		if e != nil {
			t.Fatal(e)
		}
		request(local, "target", loop, false, want)
		after, e := readStates(db)
		if e != nil || before["target"] != after["target"] || before["rated"] != after["rated"] {
			t.Fatal("feedback was modified")
		}
	}
	check(`{"up":4,"down":0,"examples":[{"id":4,"direction":"up","label":"TEST-104"},{"id":7,"direction":"up","label":"TEST-107"},{"id":6,"direction":"up","label":"TEST-106"}]}`)
	exec("UPDATE media SET rating='dislike',reason='theme' WHERE id='target'")
	check(`{"up":0,"down":1,"examples":[{"id":8,"direction":"down","label":"TEST-108"}]}`)
	for _, reason := range []string{"quality", "duplicate", "subtitles", ""} {
		if reason == "" {
			exec("UPDATE media SET rating='',reason='' WHERE id='target'")
		} else {
			exec("UPDATE media SET reason='" + reason + "' WHERE id='target'")
		}
		check(`{"up":0,"down":0,"examples":[]}`)
	}
	exec("DELETE FROM active WHERE id='target'")
	request(local, "target", loop, false, "")
	household, err := openStore(":memory:", items)
	if err != nil {
		t.Fatal(err)
	}
	defer household.Close()
	other := http.NewServeMux()
	registerRanking(other, items, household)
	request(localInsights(other), "target", loop, false, "")
}
