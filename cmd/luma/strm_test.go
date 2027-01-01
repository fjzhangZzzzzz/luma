package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSTRM(t *testing.T) {
	const prefix = "/d/115/videos/Movies/"
	const secret = "synthetic+secret"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/p/115/videos/Movies/示例 1.mp4" || r.URL.Query().Get("sign") != secret || len(r.URL.Query()) != 1 || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected proxy request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Set-Cookie", secret)
		switch r.Header.Get("Range") {
		case "bytes=1-3":
			w.Header().Set("Content-Range", "bytes 1-3/8")
			w.Header().Set("Content-Length", "3")
			w.WriteHeader(206)
			if r.Method == "GET" {
				w.Write([]byte("abc"))
			}
		case "bytes=9-":
			w.Header().Set("Content-Range", "bytes */8")
			http.Error(w, secret, 416)
		case "bytes=8-":
			http.Error(w, secret, 403)
		default:
			http.Redirect(w, r, "/escape?sign="+secret, 302)
		}
	}))
	defer s.Close()
	root := t.TempDir()
	folder := filepath.Join(root, "season")
	if e := os.Mkdir(folder, 0700); e != nil {
		t.Fatal(e)
	}
	for k, v := range map[string]string{"clip.STRM": "\ufeff" + s.URL + prefix + "%E7%A4%BA%E4%BE%8B%201.mp4?sign=synthetic%2Bsecret\r\n", "clip.nfo": "<movie><title>样片</title></movie>", "clip-poster.jpg": "\xff\xd8\xffimage", "ignore.txt": "skip"} {
		if e := os.WriteFile(filepath.Join(folder, k), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	items, e := scanSTRM(root, s.URL, prefix)
	if e != nil || len(items) != 1 || items[0].details.Title != "样片" || items[0].poster == nil {
		t.Fatal("scan failed", e)
	}
	h := server(items, nil)
	check := func(method, route, rg string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:18096"+route, nil)
		r.Header.Set("Authorization", "client")
		r.Header.Set("Cookie", "private=yes")
		r.Header.Set("Range", rg)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), s.URL) || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("unexpected or unsafe response: %d", w.Code)
		}
		return w
	}
	check("GET", "/api/v1/library", "", 200)
	check("GET", items[0].details.Poster, "", 200)
	route := "/api/v1/media/" + items[0].ID + "?sign=foreign"
	if w := check("GET", route, "bytes=1-3", 206); w.Body.String() != "abc" || w.Header().Get("Content-Range") != "bytes 1-3/8" {
		t.Fatal("bad range")
	}
	if w := check("HEAD", route, "bytes=1-3", 206); w.Body.Len() != 0 || w.Header().Get("Content-Length") != "3" {
		t.Fatal("bad HEAD")
	}
	check("GET", route, "bytes=9-", 416)
	check("GET", route, "bytes=8-", 502)
	check("GET", route, "", 502)
	check("POST", route, "", 405)
}

func TestSTRMRejectsUnsafeTargets(t *testing.T) {
	root := t.TempDir()
	const origin = "https://media.invalid"
	const prefix = "/d/115/videos/TV/"
	const base = origin + prefix
	write := func(name, raw string) {
		if e := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("a.strm", base+"clip.mkv")
	for i, raw := range []string{"", base + "../private/x.mp4", base + "%2e%2e/x.mp4", base + "%252e%252e/x.mp4", base + "a%2fb.mp4", base + "a%5cb.mp4", origin + "/d/115/videos/TV2/x.mp4", origin + ".evil" + prefix + "x.mp4", "https://user@media.invalid" + prefix + "x.mp4", "//media.invalid" + prefix + "x.mp4", base + "x.mp4?token=secret", base + "x.mp4?sign=a&sign=b", base + "x.mp4#fragment", base + "x.mp4\n" + base + "y.mp4", base + "x.nfo", base + strings.Repeat("x", 8192) + ".mp4"} {
		write("b.strm", raw)
		if got, e := scanSTRM(root, origin, prefix); e != unavailable || got != nil {
			t.Fatalf("accepted case %d", i)
		}
	}
	write("b.strm", base+"b.mkv")
	for _, p := range []string{"", "/d/", "/d/115/videos/TV", "/d/115/../", "/p/115/"} {
		if _, e := scanSTRM(root, origin, p); e == nil {
			t.Fatal("unsafe prefix")
		}
	}
	for _, o := range []string{"http://example.invalid", "https://a@media.invalid", "https://media.invalid/", "file:///local", "http://8.8.8.8"} {
		if validSTRMOrigin(o) {
			t.Fatal("unsafe origin")
		}
	}
	if !validSTRMOrigin("http://192.168.1.5:5555") {
		t.Fatal("private origin rejected")
	}
}

func TestSTRMSignatureRefresh(t *testing.T) {
	const prefix = "/d/videos/Movies/"
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request escaped original origin")
		w.WriteHeader(500)
	}))
	defer trap.Close()
	for _, tc := range []struct {
		name        string
		status      int
		method      string
		replacement string
		want        int
		calls       int32
	}{
		{"changed", 403, "GET", "clip.mp4?sign=fresh%2Bsecret", 206, 2},
		{"changed-head", 401, "HEAD", "clip.mp4?sign=fresh%2Bsecret", 206, 2},
		{"gone", 410, "GET", "clip.mp4?sign=fresh%2Bsecret", 206, 2},
		{"same", 403, "GET", "clip.mp4?sign=old", 502, 1},
		{"unsigned", 403, "GET", "clip.mp4", 502, 1},
		{"missing", 403, "GET", "", 502, 1},
		{"wrong-path", 403, "GET", "other.mp4?sign=fresh", 502, 1},
		{"wrong-origin", 403, "GET", trap.URL + prefix + "clip.mp4?sign=fresh", 502, 1},
		{"traversal", 403, "GET", "%2e%2e/clip.mp4?sign=fresh", 502, 1},
		{"other-key", 403, "GET", "clip.mp4?sign=fresh&token=x", 502, 1},
		{"double-sign", 403, "GET", "clip.mp4?sign=fresh&sign=second", 502, 1},
		{"second-rejected", 403, "GET", "clip.mp4?sign=bad", 502, 2},
		{"redirect", 403, "GET", "clip.mp4?sign=redirect", 502, 2},
		{"not-expiry", 500, "GET", "clip.mp4?sign=fresh%2Bsecret", 502, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if r.Method != tc.method || r.URL.Path != "/p/videos/Movies/clip.mp4" || r.Header.Get("Range") != "bytes=4-6" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || len(r.URL.Query()) != 1 {
					t.Error("unsafe request or lost range")
					w.WriteHeader(500)
					return
				}
				w.Header().Set("Set-Cookie", "secret")
				sign := r.URL.Query().Get("sign")
				if n == 1 && sign != "old" {
					t.Error("initial signature unexpectedly changed")
				}
				switch sign {
				case "old", "bad":
					http.Error(w, "secret "+r.URL.String(), tc.status)
				case "redirect":
					http.Redirect(w, r, trap.URL+"/secret", 302)
				case "fresh+secret":
					w.Header().Set("Content-Length", "3")
					w.Header().Set("Content-Range", "bytes 4-6/10")
					w.WriteHeader(206)
					if r.Method == "GET" {
						w.Write([]byte("abc"))
					}
				default:
					t.Error("untrusted signature")
					w.WriteHeader(500)
				}
			}))
			defer srv.Close()
			root := t.TempDir()
			pointer := filepath.Join(root, "sample.strm")
			write := func(v string) {
				if e := os.WriteFile(pointer, []byte(v), 0600); e != nil {
					t.Fatal(e)
				}
			}
			write(srv.URL + prefix + "clip.mp4?sign=old")
			items, e := scanSTRM(root, srv.URL, prefix)
			if e != nil || len(items) != 1 {
				t.Fatal("scan failed")
			}
			replacement := tc.replacement
			if replacement != "" && !strings.HasPrefix(replacement, "http:") {
				replacement = srv.URL + prefix + replacement
			}
			write(replacement)
			check := func(expected int32) {
				t.Helper()
				r := httptest.NewRequest(tc.method, "/media?sign=injected", nil)
				r.Header.Set("Cookie", "private=1")
				r.Header.Set("Authorization", "Bearer private")
				r.Header.Set("Range", "bytes=4-6")
				w := httptest.NewRecorder()
				items[0].open(w, r)
				if w.Code != tc.want || calls.Load() != expected || w.Header().Get("Location") != "" || w.Header().Get("Set-Cookie") != "" {
					t.Fatalf("status %d, calls %d", w.Code, calls.Load())
				}
				wantBody := ""
				if tc.want == 206 {
					if w.Header().Get("Content-Range") != "bytes 4-6/10" {
						t.Fatal("lost response range")
					}
					if tc.method == "GET" {
						wantBody = "abc"
					}
				}
				if w.Body.String() != wantBody {
					t.Fatal("unexpected body")
				}
			}
			check(tc.calls)
			if tc.want == 206 {
				check(tc.calls + 1)
			}
			if b, e := os.ReadFile(pointer); e != nil || string(b) != replacement {
				t.Fatal("modified source pointer")
			}
		})
	}
}
