package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPlayback(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/sample.mp4", []byte("012345"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	items, err := local(root)
	if err != nil || len(items) != 1 {
		t.Fatal("local")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/list":
			if r.Header.Get("Authorization") != "private" || r.Method != "POST" {
				t.Error("auth")
			}
			io.WriteString(w, `{"code":200,"data":{"total":2,"content":[{"name":"电影 #1.mp4","sign":"hidden+key"},{"name":"dir","is_dir":true}]}}`)
		case "/p/demo/电影 #1.mp4":
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get("sign") != "hidden+key" || r.Header.Get("Range") != "bytes=1-3" {
				t.Error("stream headers")
			}
			w.Header().Set("Content-Range", "bytes 1-3/6")
			w.WriteHeader(206)
			io.WriteString(w, "123")
		default:
			t.Error("unexpected path")
		}
	}))
	defer upstream.Close()
	more, err := remote(upstream.URL, "/demo", "private")
	if err != nil || len(more) != 1 {
		t.Fatal("remote")
	}
	h := server(append(items, more...))
	for _, route := range []string{"/", "/media/0", "/media/1"} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:18096"+route, nil)
		req.Header.Set("Range", "bytes=1-3")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		if route == "/" {
			if !strings.Contains(body, "电影") || strings.Contains(body, "hidden") || strings.Contains(body, "private") {
				t.Fatal("index")
			}
		} else if w.Code != 206 || body != "123" || w.Header().Get("Content-Range") != "bytes 1-3/6" {
			t.Fatal("range", route)
		}
		req.Host = "invalid.example"
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("host")
		}
	}
}
