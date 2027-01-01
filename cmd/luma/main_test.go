package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	items, err := local(root, false)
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
	h := server(append(items, more...), nil)
	for _, route := range []string{"/api/v1/library", "/media/0", "/media/1", "/api/v1/media/" + more[0].ID} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:18096"+route, nil)
		req.Header.Set("Range", "bytes=1-3")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		if route == "/api/v1/library" {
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

func TestCatalogIdentity(t *testing.T) {
	makeItem := func(folder string) item {
		return item{metadata{}, nil, "same.mp4", "Local", identify("Local", folder, "same.mp4"), func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, folder) }}
	}
	a, b := makeItem("first"), makeItem("second")
	if a.ID == b.ID || a.ID == identify("OpenList", "first", "same.mp4") {
		t.Fatal("id collision")
	}
	for _, items := range [][]item{{a, b}, {b, a}, {}} {
		h := server(items, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/library", nil))
		var catalog []entry
		if json.Unmarshal(w.Body.Bytes(), &catalog) != nil || catalog == nil || len(catalog) != len(items) {
			t.Fatal("bad catalog")
		}
		if strings.Contains(w.Body.String(), "first") {
			t.Fatal("folder leaked")
		}
		for i, x := range catalog {
			if x.ID != items[i].ID || x.Stream != "/api/v1/media/"+x.ID {
				t.Fatal("bad stream id")
			}
		}
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/media/"+a.ID, nil))
		if len(items) > 0 && w.Body.String() != "first" || len(items) == 0 && w.Code != 404 {
			t.Fatal("wrong media after reorder")
		}
		for _, route := range []string{"/", "/api/v1/library", "/api/v1/media/" + a.ID} {
			req := httptest.NewRequest("GET", "http://127.0.0.1:18096"+route, nil)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			w = httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 403 {
				t.Fatal("cross-site access")
			}
		}
	}
}

func TestLocalMetadata(t *testing.T) {
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(dir+"/"+name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("sample.mp4", "video")
	put("sample.nfo", `<movie><title>测试</title><plot>简介</plot><year>2025</year><actor><name>Alex</name></actor><genre>Drama</genre><thumb>https://invalid.example/no</thumb></movie>`)
	put("sample-poster.jpg", "\xff\xd8\xff\xe0")
	items, e := local(root, false)
	if e != nil || len(items) != 1 {
		t.Fatal(e)
	}
	m := items[0].details
	if m.Title != "测试" || m.Plot != "简介" || m.Year != "2025" || len(m.Actors) != 1 || m.Actors[0] != "Alex" || len(m.Genres) != 1 || m.Poster == "" {
		t.Fatal(m)
	}
	h := server(items, nil)
	check := func(status int) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096"+m.Poster, nil))
		if w.Code != status {
			t.Fatal(w.Code)
		}
	}
	check(200)
	put("sample-poster.jpg", "<script>invalid</script>")
	check(404)
	put("sample.nfo", "<movie><title>broken")
	items, e = local(root, false)
	if e != nil || len(items) != 1 || items[0].details.Title != "" {
		t.Fatal("bad NFO fallback")
	}
}

func TestMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"a.nfo": "<movie><title>Demo</title></movie>", "b.nfo": "broken", "a.mp4": "video", "a.jpg": "picture"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	items, e := preview(root)
	if e != nil || len(items) != 1 || items[0].details.Title != "Demo" {
		t.Fatal("preview")
	}
	api := server(items, nil)
	for _, route := range []string{"/media/0", "/api/v1/media/" + items[0].ID, "/api/v1/poster/" + items[0].ID} {
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096"+route, nil))
		if w.Code != 404 {
			t.Fatal("preview exposed media")
		}
	}
}

func TestOptInArtwork(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"a-poster.jpg", "a-backdrop.jpg", "other-poster.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("\xff\xd8\xff\xe0"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	items := []item{{Source: "NFO", ID: "record", Name: "a.nfo"}}
	attachArtwork(root, items)
	h := server(items, nil)
	for path, want := range map[string]int{"/api/v1/poster/record": 200, "/api/v1/backdrop/record": 200, "/api/v1/poster/other": 404, "/media/0": 404} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18096"+path, nil))
		if w.Code != want {
			t.Fatal(path, w.Code)
		}
	}
}

func TestRecursiveLibrary(t *testing.T) {
	dir := t.TempDir()
	for _, folder := range []string{"", "A/Season 1", "B", ".scratch"} {
		base := filepath.Join(dir, folder)
		if e := os.MkdirAll(base, 0700); e != nil {
			t.Fatal(e)
		}
		for file, data := range map[string]string{"clip.mp4": "video" + folder, "clip.nfo": "<movie><title>title" + folder + "</title></movie>", "clip-poster.jpg": "\xff\xd8\xff" + folder} {
			if e := os.WriteFile(filepath.Join(base, file), []byte(data), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	flat, e := local(root, false)
	if e != nil || len(flat) != 1 {
		t.Fatal(e, len(flat))
	}
	all, e := local(root, true)
	if e != nil || len(all) != 3 {
		t.Fatal(e, len(all))
	}
	h := server(all, nil)
	for _, folder := range []string{"", "A/Season 1", "B"} {
		id := identify("Local", root.Name(), filepath.ToSlash(filepath.Join(folder, "clip.mp4")))
		if folder == "" && id != flat[0].ID {
			t.Fatal("changed root id")
		}
		for route, want := range map[string]string{"media": "video" + folder, "poster": "\xff\xd8\xff" + folder} {
			r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/"+route+"/"+id, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 || w.Body.String() != want {
				t.Fatalf("wrong %s for %s", route, folder)
			}
		}
		found := false
		for _, x := range all {
			if x.ID == id && x.Name == "clip.mp4" && x.details.Title == "title"+folder {
				found = true
			}
		}
		if !found {
			t.Fatal("missing nested metadata", folder)
		}
	}
}
