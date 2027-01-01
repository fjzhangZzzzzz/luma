package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

type item struct {
	Name, Source string
	open         http.HandlerFunc
}

var page = template.Must(template.New("home").Parse(`<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>Luma</title>
<style>body{background:#10131d;color:white;max-width:900px;margin:3% auto;padding:16px;font:16px system-ui}h1{color:#9bafff}video{width:100%;max-height:54vh;background:black}button{display:block;text-align:left;width:100%;padding:16px;background:#202737;color:white;border:0;margin:6px 0;font:inherit;cursor:pointer}button:hover,button:focus{background:#394976}small{color:#b3c6ff}</style>
<h1>Luma</h1><video controls playsinline></video><h2>媒体库</h2>{{range $i,$v:=.}}<button data-src="/media/{{$i}}"><small>{{$v.Source}}</small>　{{$v.Name}}</button>{{else}}没有找到视频{{end}}
<script>const v=document.querySelector('video');for(const b of document.querySelectorAll('button'))b.onclick=()=>{v.src=b.dataset.src;v.play()}</script>`))

func video(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\:") && strings.Contains("|.mp4|.mkv|.webm|.mov|.m4v|.avi|.ts|", "|"+strings.ToLower(path.Ext(name))+"|") && !strings.Contains(name, "|")
}
func local(root *os.Root) ([]item, error) {
	d, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer d.Close()
	files, e := d.ReadDir(-1)
	if e != nil {
		return nil, e
	}
	var out []item
	for _, f := range files {
		name := f.Name()
		if !f.Type().IsRegular() || !video(name) {
			continue
		}
		out = append(out, item{name, "Local", func(w http.ResponseWriter, r *http.Request) {
			file, e := root.Open(name)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			defer file.Close()
			info, e := file.Stat()
			if e != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			http.ServeContent(w, r, name, info.ModTime(), file)
		}})
	}
	return out, nil
}
func server(items []item) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { page.Execute(w, items) })
	for i, v := range items {
		mux.HandleFunc(fmt.Sprintf("GET /media/%d", i), v.open)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:18096" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Forbidden", 403)
			return
		}
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

var unavailable = errors.New("OpenList unavailable or invalid response")
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func remote(base, dir, token string) ([]item, error) {
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) || !strings.HasPrefix(dir, "/") || path.Clean(dir) != dir {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out []item
	seen := map[string]bool{}
	total := -1
	for n := 1; n <= 100; n++ {
		b, _ := json.Marshal(map[string]any{"path": dir, "page": n, "per_page": 100, "refresh": false})
		req, e := http.NewRequestWithContext(ctx, "POST", base+"/api/fs/list", strings.NewReader(string(b)))
		if e != nil {
			return nil, unavailable
		}
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		if e != nil {
			return nil, unavailable
		}
		var v struct {
			Code int
			Data struct {
				Total   int
				Content []struct {
					Name, Sign string
					Dir        bool `json:"is_dir"`
				}
			}
		}
		e = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v)
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || v.Code != 200 || n > 1 && total != v.Data.Total {
			return nil, unavailable
		}
		total = v.Data.Total
		for _, f := range v.Data.Content {
			if seen[f.Name] {
				return nil, unavailable
			}
			seen[f.Name] = true
			if f.Dir || !video(f.Name) {
				continue
			}
			stream := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/p" + path.Join(dir, f.Name)}
			if f.Sign != "" {
				stream.RawQuery = url.Values{"sign": {f.Sign}}.Encode()
			}
			out = append(out, item{f.Name, "OpenList", func(w http.ResponseWriter, r *http.Request) {
				q, e := http.NewRequestWithContext(r.Context(), r.Method, stream.String(), nil)
				if e != nil {
					http.Error(w, "Invalid media", 502)
					return
				}
				q.Header.Set("Accept-Encoding", "identity")
				if h := r.Header.Get("Range"); h != "" {
					q.Header.Set("Range", h)
				}
				res, e := client.Do(q)
				if e != nil {
					http.Error(w, "Stream unavailable", 502)
					return
				}
				defer res.Body.Close()
				if res.StatusCode != 200 && res.StatusCode != 206 && res.StatusCode != 416 {
					http.Error(w, "Stream unavailable", 502)
					return
				}
				for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
					if h := res.Header.Get(k); h != "" {
						w.Header().Set(k, h)
					}
				}
				typ := mime.TypeByExtension(path.Ext(f.Name))
				if !strings.HasPrefix(typ, "video/") {
					typ = "application/octet-stream"
				}
				w.Header().Set("Content-Type", typ)
				w.WriteHeader(res.StatusCode)
				io.Copy(w, res.Body)
			}})
		}
		if len(seen) == total {
			return out, nil
		}
		if len(v.Data.Content) == 0 {
			return nil, unavailable
		}
	}
	return nil, unavailable
}
func main() {
	folder := flag.String("local", "", "local media folder")
	base := flag.String("openlist", "", "OpenList origin without trailing slash")
	dir := flag.String("dir", "", "OpenList folder")
	flag.Parse()
	var items []item
	if *folder != "" {
		root, e := os.OpenRoot(*folder)
		if e != nil {
			log.Fatal("Cannot open media folder")
		}
		defer root.Close()
		items, e = local(root)
		if e != nil {
			log.Fatal("Cannot list folder")
		}
	}
	if *base != "" {
		more, e := remote(*base, *dir, os.Getenv("LUMA_OPENLIST_TOKEN"))
		if e != nil {
			log.Fatal(e)
		}
		items = append(items, more...)
	}
	if *folder == "" && *base == "" {
		flag.Usage()
		return
	}
	log.Print("http://127.0.0.1:18096")
	s := http.Server{Addr: "127.0.0.1:18096", Handler: server(items), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(s.ListenAndServe())
}
