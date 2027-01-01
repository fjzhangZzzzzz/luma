package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuestBoundary(t *testing.T) {
	var items []item
	for _, title := range []string{"Seed", "Visible", "Private"} {
		id := identify("Local", "example", title)
		serve := func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(title)) }
		items = append(items, item{ID: id, Name: title + ".mp4", Source: "Local", open: serve, poster: serve, details: metadata{
			Title: title, Actors: []string{"Shared"}, Poster: "/api/v1/poster/" + id, Backdrop: "/api/v1/backdrop/" + id, background: serve}})
	}
	a, b, c := items[0].ID, items[1].ID, items[2].ID
	db, e := openStore(":memory:", items)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("UPDATE media SET position=41,duration=90,rating='dislike' WHERE id=?", a); e != nil {
		t.Fatal(e)
	}
	p, e := loadPairing(db)
	if e != nil {
		t.Fatal(e)
	}
	app := server(items, db)
	device, admin := p.device(app), p.web(app)
	call := func(token, method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:18097/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token == "" {
			r.Header.Set("X-Luma-Pair", "start")
		} else {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		device.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d wanted %d", path, w.Code, status)
		}
		return w.Body.String()
	}
	pair := func() string {
		t.Helper()
		var response struct{ Token, Code string }
		if json.Unmarshal([]byte(call("", "POST", "pair", "", 200)), &response) != nil {
			t.Fatal("pairing")
		}
		body, _ := json.Marshal(map[string][]string{"ids": {a, b}})
		r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/device", strings.NewReader(string(body)))
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("X-Luma-Device", response.Code)
		r.Header.Set("X-Luma-Scope", "selected")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal("confirmation", w.Code)
		}
		return response.Token
	}
	first, second := pair(), pair()
	for _, path := range []string{"library", "state", "recommendations"} {
		s := call(first, "GET", path, "", 200)
		if strings.Contains(s, c) || strings.Contains(s, "Private") || strings.Contains(s, "dislike") {
			t.Fatal("cross-profile response", path)
		}
	}
	for _, group := range []string{"media/", "poster/", "backdrop/"} {
		call(first, "GET", group+c, "", 404)
		if call(first, "GET", group+a, "", 200) != "Seed" {
			t.Fatal(group)
		}
	}
	call(first, "POST", "state", `{"action":"favorite","id":"`+c+`","favorite":true}`, 404)
	call(first, "POST", "state", `{"action":"rating","id":"`+a+`","rating":"like"}`, 204)
	call(first, "POST", "state", `{"action":"progress","id":"`+a+`","t":9,"d":60}`, 204)
	var ranked []recommendation
	if json.Unmarshal([]byte(call(first, "GET", "recommendations", "", 200)), &ranked) != nil || len(ranked) != 1 || ranked[0].ID != b {
		t.Fatal("guest ranking")
	}
	if strings.TrimSpace(call(second, "GET", "recommendations", "", 200)) != "[]" {
		t.Fatal("leaked recommendation")
	}
	var other map[string]state
	if json.Unmarshal([]byte(call(second, "GET", "state", "", 200)), &other) != nil || len(other) != 2 || other[a] != (state{}) {
		t.Fatal("leaked guest state")
	}
	call(first, "POST", "state", `{"action":"clear"}`, 204)
	owner, e := readStates(db)
	if e != nil || owner[a].T != 41 || owner[a].Rating != "dislike" || owner[c].Favorite {
		t.Fatal("owner changed")
	}
}
