package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRemoteTree(t *testing.T) {
	pages := map[string][]string{
		"/library":             {`{"code":200,"data":{"total":3,"content":[{"name":"clip.mp4"},{"name":"Season 1","is_dir":true}]}}`, `{"code":200,"data":{"total":3,"content":[{"name":".private","is_dir":true}]}}`},
		"/library/Season 1":    {`{"code":200,"data":{"total":1,"content":[{"name":"专题","is_dir":true}]}}`},
		"/library/Season 1/专题": {`{"code":200,"data":{"total":1,"content":[{"name":"clip.mp4","sign":"test+value"}]}}`},
	}
	calls := make(chan string, 16)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/p/library/Season 1/专题/clip.mp4" {
			if r.Header.Get("Authorization") != "" || r.URL.Query().Get("sign") != "test+value" || r.Header.Get("Range") != "bytes=1-3" {
				t.Error("incorrect stream headers")
			}
			w.WriteHeader(206)
			io.WriteString(w, "123")
			return
		}
		if r.Method != "POST" || r.URL.Path != "/api/fs/list" || r.Header.Get("Authorization") != "test" {
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		var req struct {
			Path    string
			Page    int
			Refresh bool
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Refresh || req.Page < 1 || req.Page > len(pages[req.Path]) {
			t.Error("unexpected list")
			w.WriteHeader(400)
			return
		}
		calls <- req.Path
		io.WriteString(w, pages[req.Path][req.Page-1])
	}))
	defer s.Close()
	tree, e := remoteTree(s.URL, "/library", "test")
	if e != nil || len(tree) != 2 || len(calls) != 4 {
		t.Fatalf("tree %v %d %d", e, len(tree), len(calls))
	}
	flat, e := remote(s.URL, "/library", "test")
	if e != nil || len(flat) != 1 || flat[0].ID != tree[0].ID || tree[0].ID == tree[1].ID {
		t.Fatal("unstable file identity")
	}
	r := httptest.NewRequest("GET", "/media", nil)
	r.Header.Set("Range", "bytes=1-3")
	w := httptest.NewRecorder()
	tree[1].open(w, r)
	if w.Code != 206 || w.Body.String() != "123" {
		t.Fatal("nested stream")
	}
}

func TestRemoteTreeRejectsBadListing(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../escape", "dir/name", "dir\\name", "%2e%2e", "%2Foutside", "%252foutside", "\u0000"} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Path string }
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/base" {
					t.Error("unexpected traversal")
					w.WriteHeader(400)
					return
				}
				encoded, _ := json.Marshal(name)
				io.WriteString(w, `{"code":200,"data":{"total":1,"content":[{"is_dir":true,"name":`+string(encoded)+`}]}}`)
			}))
			defer s.Close()
			if got, e := remoteTree(s.URL, "/base", "test"); e == nil || got != nil {
				t.Fatal("bad segment accepted")
			}
		})
	}
}

func TestRemoteTreeNoPartialResult(t *testing.T) {
	for _, child := range []string{
		`{"code":500}`, `not-json`,
		`{"code":200,"data":{"total":2,"content":[{"name":"x","is_dir":true},{"name":"x","is_dir":true}]}}`,
		`{"code":200,"data":{"total":1,"content":[]}}`,
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Path string }
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				w.WriteHeader(400)
				return
			}
			if req.Path == "/" {
				io.WriteString(w, `{"code":200,"data":{"total":2,"content":[{"name":"clip.mp4"},{"name":"child","is_dir":true}]}}`)
				return
			}
			io.WriteString(w, child)
		}))
		got, e := remoteTree(s.URL, "/", "test")
		s.Close()
		if e == nil || got != nil {
			t.Fatal("partial result returned")
		}
	}
}

func TestRemoteTreeRejectsUnsafeRootsAndStreams(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/valid" {
			t.Error("unsafe root reached server")
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, `{"code":200,"data":{"total":1,"content":[{"name":"..%2foutside.mp4"}]}}`)
	}))
	defer s.Close()
	for _, root := range []string{"", "relative", "/a/../b", "/a//b", "/%2e%2e", "/valid"} {
		if got, e := remoteTree(s.URL, root, "test"); e == nil || got != nil {
			t.Errorf("accepted unsafe listing for %q", root)
		}
	}
}
