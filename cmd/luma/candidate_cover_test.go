package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCandidateCoverPrivacy(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db"), "")
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	handler := candidateCovers(db, root, "", http.NotFoundHandler())
	const path = "/api/v1/candidate-cover/1"
	get := func(url, site string, admin, guest bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096"+url, nil)
		r.RemoteAddr = "127.0.0.1:8080"
		r.Header.Set("Sec-Fetch-Site", site)
		if guest {
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, guestAccess{}))
		}
		h := handler
		if admin {
			h = localInsights(handler)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", url, w.Code, want)
		}
		return w
	}
	const local = "/api/v1/local-candidate-cover/1"
	const library = "/api/v1/library"
	if get(library, "same-origin", true, false, 404).Header().Get("X-Luma-Local-Covers") != "1" ||
		get(library, "same-origin", true, true, 404).Header().Get("X-Luma-Local-Covers") != "" ||
		get(library, "same-origin", false, false, 404).Header().Get("X-Luma-Local-Covers") != "" {
		t.Fatal("incorrect local cover visibility")
	}
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "TEST-1.jpg"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	get(path, "same-origin", true, false, 404)
	write([]byte("invalid"))
	get(path, "same-origin", true, false, 404)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 4097, 1)), nil); err != nil {
		t.Fatal(err)
	}
	write(buf.Bytes())
	get(path, "same-origin", true, false, 404)
	buf.Reset()
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 32, 24)), nil); err != nil {
		t.Fatal(err)
	}
	write(append(buf.Bytes(), []byte("secret-marker")...))
	for _, site := range []string{"cross-site", "same-site", "none", ""} {
		get(path, site, true, false, 403)
		get(local, site, true, false, 403)
	}
	get(path, "same-origin", false, false, 403)
	get(path, "same-origin", true, true, 403)
	get(path+"?x=1", "same-origin", true, false, 403)
	get(path+"0", "same-origin", true, false, 404)
	w := get(path, "same-origin", true, false, 200)
	if _, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes())); err != nil || bytes.Contains(w.Body.Bytes(), []byte("secret-marker")) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatal("unsafe cover response")
	}
	get(local, "same-origin", false, false, 403)
	get(local, "same-origin", true, true, 403)
	get(local+"?x=1", "same-origin", true, false, 403)
	if !bytes.Equal(get(local, "same-origin", true, false, 200).Body.Bytes(), w.Body.Bytes()) {
		t.Fatal("local response differs from sanitized JPEG")
	}
	if _, err = db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	get(local, "same-origin", true, false, 404)
	handler = candidateCovers(db, nil, "", http.NotFoundHandler())
	if get(library, "same-origin", true, false, 404).Header().Get("X-Luma-Local-Covers") != "" {
		t.Fatal("local covers advertised without root")
	}
	handler = candidateCovers(db, root, "", http.NotFoundHandler())
	if _, err = db.Exec("UPDATE candidates SET code='../TEST-1'"); err != nil {
		t.Fatal(err)
	}
	get(path, "same-origin", true, false, 404)
}

func TestCandidateCoverProvider(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db"), "")
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 36, 24)), nil); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RequestURI() != "/covers/TEST-1.jpg" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Referer() != "" || r.Header.Get("Accept") != "image/jpeg" {
			t.Error("unexpected provider request")
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(append(buf.Bytes(), []byte("private")...))
	}))
	defer provider.Close()
	handler := localInsights(candidateCovers(db, root, provider.URL+"/covers", http.NotFoundHandler()))
	path := "/api/v1/candidate-cover/1"
	get := func(site string, want int, n int32) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096"+path, nil)
		r.RemoteAddr = "127.0.0.1:8080"
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Cookie", "private")
		r.Header.Set("Authorization", "private")
		r.Header.Set("Referer", "http://127.0.0.1:18096/")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || calls.Load() != n || bytes.Contains(w.Body.Bytes(), []byte("private")) {
			t.Fatal(w.Code, calls.Load())
		}
	}
	get("cross-site", 403, 0)
	for _, status := range []string{"approved", "archived", "pending"} {
		if _, err = db.Exec("UPDATE candidates SET status=?", status); err != nil {
			t.Fatal(err)
		}
		if status != "pending" {
			get("same-origin", 404, 0)
		}
	}
	file := filepath.Join(dir, "TEST-1.jpg")
	if err = os.WriteFile(file, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	get("same-origin", 404, 0)
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	path = "/api/v1/local-candidate-cover/1"
	get("same-origin", 404, 0)
	path = "/api/v1/candidate-cover/1"
	get("same-origin", 200, 1)
	get("same-origin", 200, 1)
	path = "/api/v1/local-candidate-cover/1"
	get("same-origin", 404, 1)
	path = "/api/v1/candidate-cover/1"
	if err = os.WriteFile(file, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	get("same-origin", 404, 1)
}

func TestCoverCacheLimitsAndRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/other", 302)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("ignored"))
	}))
	defer server.Close()
	c := coverCache{entries: map[string]coverEntry{}}
	for i := 0; i < 128; i++ {
		c.entries[string(rune(i+1))] = coverEntry{expires: time.Now().Add(time.Hour)}
	}
	ctx := context.Background()
	key := server.URL + "/redirect"
	for i := 0; i < 2; i++ {
		if c.get(ctx, key) != nil || calls.Load() != 1 || len(c.entries) != 128 {
			t.Fatal("redirect, eviction or negative cache")
		}
	}
	c.entries[key] = coverEntry{}
	c.get(ctx, key)
	if calls.Load() != 2 {
		t.Fatal("miss after expiration")
	}
	if fetchCover(ctx, server.URL+"/other") != nil || calls.Load() != 3 {
		t.Fatal("wrong content type")
	}
}

func TestPrivatePosterRequiresMatchingImport(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 12, 18)), nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "TEST-1.jpg")
	if err = os.WriteFile(path, append(buf.Bytes(), []byte("PRIVATE-MARKER")...), 0600); err != nil {
		t.Fatal(err)
	}
	attach := privatePoster(root)
	match := true
	x := item{ID: "file", details: metadata{matchesImport: func(s, m int64) bool { return match && s == 2 && m == 3 }}}
	attach(&x, "../TEST-1", 2, 3)
	if x.poster != nil {
		t.Fatal("unsafe name")
	}
	x.details.Poster = "/existing"
	attach(&x, "TEST-1", 2, 3)
	if x.poster != nil || x.details.Poster != "/existing" {
		t.Fatal("overrode sidecar")
	}
	x.details.Poster = ""
	attach(&x, "TEST-1", 2, 3)
	if x.poster == nil || x.details.Poster != "/api/v1/poster/file" {
		t.Fatal("missing poster")
	}
	get := func(admin bool, site string, want int) {
		t.Helper()
		var h http.Handler = x.poster
		if admin {
			h = localInsights(h)
		}
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096"+x.details.Poster, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || bytes.Contains(w.Body.Bytes(), []byte("PRIVATE-MARKER")) {
			t.Fatalf("poster response %d", w.Code)
		}
	}
	get(false, "same-origin", 403)
	get(true, "cross-site", 403)
	get(true, "same-origin", 200)
	match = false
	get(true, "same-origin", 404)
	match = true
	if err = os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	get(true, "same-origin", 404)
}

func TestPublisherCoverScope(t *testing.T) {
	const link = "https://cdn.up-timely.com/image/2/content/12345/abcdefgh123.jpg"
	for _, src := range []string{link, "https://example.invalid/image/2/content/12345/abcdefgh123.jpg", link + "?track=1"} {
		art := map[string]string{}
		_, err := parseListingArt([]byte(`<div class="c-card"><a href="https://attackers.net/works/detail/test123"><img data-src="`+src+`"/></a></div>`), publisherReleases, art)
		if err != nil || (art["TEST-123"] == link) != (src == link) {
			t.Fatal("封面来源校验失败", err)
		}
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var data bytes.Buffer
	if jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 4, 6)), nil) != nil {
		t.Fatal("测试图片")
	}
	if savePublisherJPEG(root, "TEST-123", data.Bytes()) != nil || savePublisherJPEG(root, "TEST-123", data.Bytes()) == nil || savePublisherJPEG(root, "../bad", data.Bytes()) == nil || savePublisherJPEG(root, "TEST-234", []byte("bad")) == nil {
		t.Fatal("封面发布校验失败")
	}
}

func TestCoverBatchOrder(t *testing.T) {
	picks := []coverPick{{"a", 120000, false}, {"b", 119000, true}, {"c", 61000, true}, {"d", 60000, true}}
	orderCovers(picks)
	for i, want := range []string{"b", "c", "a", "d"} {
		if picks[i].code != want {
			t.Fatal(picks)
		}
	}
}
