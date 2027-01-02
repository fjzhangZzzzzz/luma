package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewPaste(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "paste.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initQueue(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO candidates(code,title,height,classic,qualified,story,subtitles,status) VALUES('OLD-123','original',720,0,0,0,0,'archived')"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerPaste(mux, db)
	local := localInsights(mux)
	const origin = "http://127.0.0.1:18096"
	post := func(h http.Handler, text, preview string, want int) string {
		t.Helper()
		data, err := json.Marshal(map[string]string{"text": text, "preview": preview})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", origin+"/api/v1/review/paste", bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:9000"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("paste status %d, want %d: %s", w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM candidates").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("got %d candidates, want %d", n, want)
		}
	}
	const input = "TEST-123 1080p title\r\n\nTEST-123 720p duplicate\nOLD-123 replacement\nhttps://example.org/LINK-456\nABC-123 DEF-456"
	post(mux, input, "", 403)
	post(local, "  \n", "", 400)
	post(local, strings.Repeat("TEST-123\n", 201), "", 400)
	var result struct {
		Preview string
		Items   []struct {
			Code, Title string
			Height      int
		}
		Duplicates, Skipped int
	}
	if err := json.Unmarshal([]byte(post(local, input, "", 200)), &result); err != nil {
		t.Fatal(err)
	}
	if result.Preview == "" || len(result.Items) != 1 || result.Duplicates != 2 || result.Skipped != 2 {
		t.Fatalf("unexpected preview: %+v", result)
	}
	item := result.Items[0]
	if item.Code != "TEST-123" || item.Height != 1080 || !strings.Contains(item.Title, "title") {
		t.Fatalf("unexpected item: %+v", item)
	}
	post(mux, input, result.Preview, 403)
	post(local, input+"\nNEW-234", result.Preview, 409)
	count(1)
	post(local, input, result.Preview, 204)
	post(local, input, result.Preview, 409)
	count(2)
	var matches int
	if err := db.QueryRow("SELECT count(*) FROM candidates WHERE (code=? AND title=? AND height=? AND status='pending') OR (code='OLD-123' AND title='original' AND height=720 AND status='archived')", item.Code, item.Title, item.Height).Scan(&matches); err != nil {
		t.Fatal(err)
	}
	if matches != 2 {
		t.Fatal("confirmation must add only the previewed pending item and preserve the archive")
	}
}
