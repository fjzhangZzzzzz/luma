package main

import (
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

func validSTRMOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host {
		return false
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && (ip.IsLoopback() || ip.IsPrivate())
}

func validSTRMPath(p string) bool {
	return utf8.ValidString(p) && path.Clean(p) == p && !strings.ContainsAny(p, "%\\?#") && strings.IndexFunc(p, unicode.IsControl) < 0
}

// STRM files are data, never a source of arbitrary network destinations.
func strmTarget(raw, origin, prefix string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme+"://"+u.Host != origin || strings.ContainsAny(raw, "#\n\r\t") ||
		!strings.HasPrefix(u.Path, prefix) || !validSTRMPath(u.Path) || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || !video(path.Base(u.Path)) {
		return nil, unavailable
	}
	args, e := url.ParseQuery(u.RawQuery)
	if e != nil || len(args) > 0 && (len(args) != 1 || len(args["sign"]) != 1 || args.Get("sign") == "") {
		return nil, unavailable
	}
	u.Path = "/p/" + strings.TrimPrefix(u.Path, "/d/")
	u.RawPath = ""
	u.RawQuery = args.Encode()
	return u, nil
}

func readSTRMPointer(dir *os.Root, rel, origin, prefix string) (*url.URL, error) {
	raw := strings.TrimSpace(strings.TrimPrefix(string(sidecar(dir, rel, 8192)), "\ufeff"))
	return strmTarget(raw, origin, prefix)
}

func strmRequest(r *http.Request, target *url.URL) (*http.Response, error) {
	req, e := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if e != nil {
		return nil, unavailable
	}
	req.Header.Set("Accept-Encoding", "identity")
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	return client.Do(req)
}

func strmProxy(initial *url.URL, refresh func() (*url.URL, error)) http.HandlerFunc {
	// URLs are immutable. Concurrent seeks may validate different generations;
	// a late result must not overwrite a newer verified signature.
	var current atomic.Pointer[url.URL]
	current.Store(initial)
	open := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		target := current.Load()
		res, e := strmRequest(r, target)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		if target.RawQuery != "" && (res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 410) {
			res.Body.Close()
			if r.Context().Err() != nil {
				w.WriteHeader(502)
				return
			}
			fresh, err := refresh()
			if err != nil || fresh.Scheme != target.Scheme || fresh.Host != target.Host || fresh.Path != target.Path || fresh.RawQuery == "" || fresh.RawQuery == target.RawQuery {
				w.WriteHeader(502)
				return
			}
			res, e = strmRequest(r, fresh)
			if e != nil {
				w.WriteHeader(502)
				return
			}
			if res.StatusCode == 200 || res.StatusCode == 206 {
				current.CompareAndSwap(target, fresh)
			}
		}
		owned := false
		defer func() {
			if !owned {
				res.Body.Close()
			}
		}()
		if res.StatusCode != 200 && res.StatusCode != 206 && res.StatusCode != 416 {
			w.WriteHeader(502)
			return
		}
		for _, key := range []string{"Accept-Ranges", "Content-Range", "Content-Length"} {
			if key == "Content-Length" && res.StatusCode == 416 {
				continue
			}
			if v := res.Header.Get(key); v != "" {
				w.Header().Set(key, v)
			}
		}
		typ := mime.TypeByExtension(path.Ext(target.Path))
		if !strings.HasPrefix(typ, "video/") {
			typ = "application/octet-stream"
		}
		w.Header().Set("Content-Type", typ)
		w.WriteHeader(res.StatusCode)
		if r.Method == "GET" && res.StatusCode != 416 {
			if dst, ok := w.(*prefixResponse); ok && dst.take(res) {
				owned = true
				return
			}
			io.Copy(w, res.Body)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if p, ok := r.Context().Value(prefixKey{}).(*startupPrefix); ok && p.serve(w, r, open) {
			return
		}
		open(w, r)
	}
}

func scanSTRM(root, origin, allowedPrefix string) ([]item, error) {
	if !validSTRMOrigin(origin) || !strings.HasPrefix(allowedPrefix, "/d/") || !strings.HasSuffix(allowedPrefix, "/") || len(allowedPrefix) <= 3 || !validSTRMPath(strings.TrimSuffix(allowedPrefix, "/")) {
		return nil, unavailable
	}
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() {
		return nil, unavailable
	}
	dir, e := os.OpenRoot(root)
	if e != nil {
		return nil, unavailable
	}
	defer dir.Close()
	var items []item
	e = fs.WalkDir(dir.FS(), ".", func(rel string, f fs.DirEntry, err error) error {
		if err != nil {
			return unavailable
		}
		if f.IsDir() {
			if rel != "." && strings.HasPrefix(f.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !f.Type().IsRegular() || !strings.EqualFold(path.Ext(rel), ".strm") || strings.HasPrefix(f.Name(), ".") {
			return nil
		}
		target, err := readSTRMPointer(dir, rel, origin, allowedPrefix)
		if err != nil {
			return unavailable
		}
		refresh := func() (*url.URL, error) {
			d, e := os.OpenRoot(root)
			if e != nil {
				return nil, unavailable
			}
			defer d.Close()
			current, e := d.Stat(".")
			if e != nil || !os.SameFile(info, current) {
				return nil, unavailable
			}
			return readSTRMPointer(d, rel, origin, allowedPrefix)
		}
		x := item{Source: "STRM", Name: f.Name(), ID: identify("STRM", root, rel), open: strmProxy(target, refresh)}
		describe(dir, &x, rel)
		if x.poster != nil {
			// The scan handle closes on return. Resolve the poster in a confined root again on demand.
			id := x.ID
			x.poster = func(w http.ResponseWriter, r *http.Request) {
				d, e := os.OpenRoot(root)
				if e != nil {
					http.NotFound(w, r)
					return
				}
				defer d.Close()
				current, e := d.Stat(".")
				if e != nil || !os.SameFile(info, current) {
					http.NotFound(w, r)
					return
				}
				tmp := item{ID: id}
				describe(d, &tmp, rel)
				if tmp.poster == nil {
					http.NotFound(w, r)
					return
				}
				tmp.poster(w, r)
			}
		}
		items = append(items, x)
		return nil
	})
	if e != nil {
		return nil, unavailable
	}
	return items, nil
}
