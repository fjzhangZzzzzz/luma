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
	"testing"
)

func TestCandidateCoverPrivacy(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db"), "")
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	handler := candidateCovers(db, root, http.NotFoundHandler())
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
	}
	get(path, "same-origin", false, false, 403)
	get(path, "same-origin", true, true, 403)
	get(path+"?x=1", "same-origin", true, false, 403)
	get(path+"0", "same-origin", true, false, 404)
	w := get(path, "same-origin", true, false, 200)
	if _, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes())); err != nil || bytes.Contains(w.Body.Bytes(), []byte("secret-marker")) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatal("unsafe cover response")
	}
	if _, err = db.Exec("UPDATE candidates SET code='../TEST-1'"); err != nil {
		t.Fatal(err)
	}
	get(path, "same-origin", true, false, 404)
}
