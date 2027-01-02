package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedDeviceScope(t *testing.T) {
	var items []item
	var ids []string
	for i := 0; i < 101; i++ {
		id := fmt.Sprintf("%064x", i+10)
		ids = append(ids, id)
		items = append(items, item{ID: id})
	}
	file := filepath.Join(t.TempDir(), "devices.sqlite")
	db, e := openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close() }()
	var web, api http.Handler
	load := func() {
		p, err := loadPairing(db)
		if err != nil {
			t.Fatal(err)
		}
		web = p.web(http.NotFoundHandler())
		api = p.device(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if g, ok := guestFrom(r); ok {
				if g.Device <= 0 || !g.IDs[ids[0]] || g.IDs[ids[100]] {
					t.Error("incorrect scope")
				}
				w.WriteHeader(202)
				return
			}
			w.WriteHeader(204)
		}))
	}
	load()
	start := func() (string, string) {
		r := httptest.NewRequest("POST", "http://127.0.0.1:18097/api/v1/pair", nil)
		r.Header.Set("X-Luma-Pair", "start")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		var v struct{ Code, Token string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal("failed to start")
		}
		return v.Code, v.Token
	}
	confirm := func(code, body string, scope ...string) int {
		r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/device", strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("X-Luma-Device", code)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for _, v := range scope {
			r.Header.Add("X-Luma-Scope", v)
		}
		w := httptest.NewRecorder()
		web.ServeHTTP(w, r)
		return w.Code
	}
	access := func(token string) int {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18097/api/v1/library", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w.Code
	}
	counts := func(devices, scopes, states int) {
		t.Helper()
		var d, s, g int
		if e := db.QueryRow("SELECT (SELECT count(*) FROM linked_devices),(SELECT count(*) FROM device_scopes),(SELECT count(*) FROM guest_state)").Scan(&d, &s, &g); e != nil || d != devices || s != scopes || g != states {
			t.Fatalf("counts %d %d %d %v", d, s, g, e)
		}
	}
	exec := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	body := func(list []string) string { b, _ := json.Marshal(map[string][]string{"ids": list}); return string(b) }
	code, owner := start()
	if confirm(code, "") != 204 || access(owner) != 204 {
		t.Fatal("owner rejected")
	}
	code, guest := start()
	one := body(ids[:1])
	for _, bad := range []string{"", "{}", "null", `{"ids":[]}`, `{"ids":null}`, one + "{}", one + strings.Repeat(" ", 8192), strings.Replace(one, "{", `{"ids":[],`, 1), strings.Replace(one, "{", `{"extra":false,`, 1), body([]string{ids[0], ids[0]}), body([]string{strings.ToUpper(ids[0])}), body([]string{strings.Repeat("f", 64)}), body([]string{"short"}), body(ids)} {
		if confirm(code, bad, "selected") != 400 || access(guest) != 401 {
			t.Fatal("bad selection authorized")
		}
	}
	for _, values := range [][]string{nil, {""}, {"owner"}, {"selected", "selected"}, {"unknown"}} {
		if confirm(code, one, values...) != 400 {
			t.Fatal("invalid or missing scope accepted")
		}
	}
	counts(1, 0, 0)
	exec("CREATE TRIGGER reject_state BEFORE INSERT ON guest_state BEGIN SELECT RAISE(ABORT,'test'); END")
	if confirm(code, one, "selected") != 500 || access(guest) != 401 {
		t.Fatal("partial pairing")
	}
	counts(1, 0, 0)
	exec("DROP TRIGGER reject_state")
	if confirm(code, body(ids[:100]), "selected") != 204 || access(guest) != 202 {
		t.Fatal("selected pairing failed")
	}
	counts(2, 1, 100)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, e = openStore(file, items)
	if e != nil {
		t.Fatal(e)
	}
	load()
	if access(guest) != 202 || access(owner) != 204 {
		t.Fatal("restart changed scope")
	}
	w := httptest.NewRecorder()
	web.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/device", nil))
	var listed []struct {
		ID         int64
		Restricted bool
		Count      int
	}
	if w.Code != 200 || strings.Contains(w.Body.String(), ids[0]) || json.Unmarshal(w.Body.Bytes(), &listed) != nil || len(listed) != 2 || listed[0].Restricted || !listed[1].Restricted || listed[1].Count != 100 {
		t.Fatal("unexpected device listing")
	}
	t.Run("only paired library GET identifies its own grant", func(t *testing.T) {
		for _, tc := range []struct {
			name, method, endpoint, token, want string
		}{
			{"owner", "GET", "library", owner, fmt.Sprint(listed[0].ID)},
			{"guest", "GET", "library", guest, fmt.Sprint(listed[1].ID)},
			{"unpaired", "GET", "library", "unknown", ""},
			{"head", "HEAD", "library", owner, ""},
			{"state", "GET", "state", guest, ""},
			{"linked", "GET", "linked", owner, ""},
			{"web", "GET", "library", owner, ""},
		} {
			handler, origin := api, "http://127.0.0.1:18097"
			if tc.name == "web" {
				handler, origin = web, "http://127.0.0.1:18096"
			}
			r := httptest.NewRequest(tc.method, origin+"/api/v1/"+tc.endpoint, nil)
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if got := w.Header().Get("X-Luma-Device-ID"); got != tc.want {
				t.Errorf("%s got grant %q, want %q", tc.name, got, tc.want)
			}
		}
	})
	if confirm(fmt.Sprintf("disconnect:%d", listed[1].ID), "") != 204 || access(guest) != 401 || access(owner) != 204 {
		t.Fatal("single revoke")
	}
	counts(1, 0, 0)
	code, guest = start()
	if confirm(code, one, "selected") != 204 {
		t.Fatal("new selected pairing failed")
	}
	exec("UPDATE device_scopes SET ids='[]'")
	if access(guest) != 403 {
		t.Fatal("invalid scope promoted to owner")
	}
	exec("DELETE FROM device_scopes")
	if access(guest) != 401 {
		t.Fatal("missing scope promoted to owner")
	}
	exec("UPDATE linked_devices SET expires=0 WHERE id<>1")
	load()
	counts(1, 0, 0)
	code, guest = start()
	if confirm(code, one, "selected") != 204 {
		t.Fatal("selected pairing failed")
	}
	exec("UPDATE linked_devices SET expires=0 WHERE id<>1")
	load()
	counts(1, 0, 0)
	if access(guest) != 401 {
		t.Fatal("expired guest")
	}
	code, guest = start()
	if confirm(code, one, "selected") != 204 || confirm("disconnect", "") != 204 || access(guest) != 401 || access(owner) != 401 {
		t.Fatal("revoke all")
	}
	counts(0, 0, 0)
}
