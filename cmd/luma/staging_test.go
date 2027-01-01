package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStagingPreview(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	const target = "TEST-1.mkv"
	request := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: target}}
	if code := reserveDispatch(db, request, rand.Text()); code != 0 {
		t.Fatal(code)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	mux := http.NewServeMux()
	registerDispatchHistory(mux, db, false, &previewSource{root: root})
	call := func(path, body string, remote bool) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		const origin = "http://127.0.0.1:18096"
		r := httptest.NewRequest(method, origin+"/api/v1/"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:9000"
		if remote {
			r.RemoteAddr = "192.0.2.1:9000"
		}
		if body != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", "application/json")
		} else if path != "dispatch" {
			r.Header.Set("Range", "bytes=1-3")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	type preview struct {
		MediaID, Decision string
		DecisionVersion   int
		CanDecide         bool
	}
	history := func(remote bool) *preview {
		t.Helper()
		w := call("dispatch", "", remote)
		if remote && w.Code == 403 {
			return nil
		}
		var rows []struct {
			ID                int
			MediaID, Decision string
			CanDecide         bool
			Staged            *preview
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].ID != 1 {
			t.Fatalf("history %d %s", w.Code, w.Body)
		}
		if rows[0].MediaID != "" || rows[0].Decision != "" || rows[0].CanDecide {
			t.Fatal("staged file became a library match")
		}
		return rows[0].Staged
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("TEST-1.mp4", "other")
	write(target, "abcdef")
	if history(false) != nil {
		t.Fatal("unaccepted dispatch exposed")
	}
	if !acceptDispatch(db, 1) {
		t.Fatal("accept failed")
	}
	if history(true) != nil {
		t.Fatal("remote staging disclosure")
	}
	p := history(false)
	if p == nil || p.MediaID == "" || !p.CanDecide || p.Decision != "" || p.DecisionVersion != 0 {
		t.Fatalf("unexpected preview %+v", p)
	}
	path := "staging/1/" + p.MediaID
	if w := call(path, "", false); w.Code != 206 || w.Body.String() != "bcd" || w.Header().Get("Content-Range") != "bytes 1-3/6" {
		t.Fatalf("range %d %q", w.Code, w.Body)
	}
	denied := func(path, body string, remote bool) {
		t.Helper()
		if w := call(path, body, remote); w.Code < 400 || w.Code >= 500 {
			t.Fatalf("expected refusal for %s, got %d", path, w.Code)
		}
	}
	const decision = "staging/decision"
	body := func(action string, version int) string {
		return fmt.Sprintf(`{"id":1,"mediaId":%q,"decision":%q,"version":%d,"confirm":true}`, p.MediaID, action, version)
	}
	archive := body("archive", 0)
	denied(path, "", true)
	denied(decision, archive, true)
	denied("staging/2/"+p.MediaID, "", false)
	if w := call(decision, archive, false); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if q := history(false); q == nil || q.Decision != "archive" || q.DecisionVersion != 1 {
		t.Fatalf("decision %+v", q)
	}
	if w := call(decision, body("keep", 0), false); w.Code != 409 {
		t.Fatal(w.Code)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM media").Scan(&count); err != nil || count != 0 {
		t.Fatal("library modified", count, err)
	}
	write(target, "replacement")
	denied(path, "", false)
	denied(decision, body("keep", 1), false)
	if q := history(false); q == nil || q.MediaID == p.MediaID || q.Decision != "" || q.DecisionVersion != 0 {
		t.Fatalf("replacement %+v", q)
	}
	if err := os.Rename(filepath.Join(dir, target), filepath.Join(dir, "other.mkv")); err != nil {
		t.Fatal(err)
	}
	if history(false) != nil {
		t.Fatal("non-exact target exposed")
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink("other.mkv", filepath.Join(dir, target)); err != nil {
			t.Skip(err)
		}
		if history(false) != nil {
			t.Fatal("symlink exposed")
		}
	})
}

func TestStagingSeparateRoot(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{dir, dir}, {child, dir}, {dir, child}} {
		if r, e := openStaging(pair[0], pair[1]); e == nil {
			r.Close()
			t.Fatal("overlapping roots")
		}
	}
	root, e := openStaging(dir, t.TempDir(), "")
	if e != nil {
		t.Fatal(e)
	}
	root.Close()
}
