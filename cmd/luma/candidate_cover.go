package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"image/jpeg"
	"io"
	"mime"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 只挂载到回环审核处理器。订阅源不能指定路径或 URL。
func candidateCovers(db *sql.DB, root *os.Root, base string, next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library" && privateReview(r) {
			w.Header().Set("X-Luma-Candidate-Covers", "1")
			if root != nil {
				w.Header().Set("X-Luma-Local-Covers", "1")
			}
		}
		next.ServeHTTP(w, r)
	})
	gate := make(chan struct{}, 2)
	cache := &coverCache{entries: make(map[string]coverEntry)}
	serve := func(w http.ResponseWriter, r *http.Request, localOnly bool) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !privateReview(r) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			w.WriteHeader(403)
			return
		}
		id, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var code, status string
		if e != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("id") || db.QueryRowContext(r.Context(), "SELECT code,status FROM candidates WHERE id=?", id).Scan(&code, &status) != nil || code == "" || planCode(code) != code {
			w.WriteHeader(404)
			return
		}
		if localOnly && (root == nil || status != "pending") {
			w.WriteHeader(404)
			return
		}
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-r.Context().Done():
			return
		}
		var data []byte
		missing := root == nil
		if root != nil {
			_, err := root.Lstat(code + ".jpg")
			missing = errors.Is(err, os.ErrNotExist)
			if err == nil {
				data = cleanCover(sidecar(root, code+".jpg", 4<<20))
			}
		}
		// 本地替代封面损坏或不可访问时，绝不能因此泄露信息。
		if !localOnly && missing && status == "pending" && base != "" {
			data = cache.get(r.Context(), strings.TrimSuffix(base, "/")+"/"+code+".jpg")
		}
		if len(data) == 0 {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(data)
	}
	mux.HandleFunc("GET /api/v1/candidate-cover/{id}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, false)
	})
	mux.HandleFunc("GET /api/v1/local-candidate-cover/{id}", func(w http.ResponseWriter, r *http.Request) {
		serve(w, r, true)
	})
	return mux
}

func cleanCover(raw []byte) []byte {
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(raw))
	if e != nil || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 6000000 {
		return nil
	}
	img, e := jpeg.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil
	}
	// 只对像素重新编码，缓存中不得保留服务商元数据。
	var out bytes.Buffer
	if jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}) != nil || out.Len() > 4<<20 {
		return nil
	}
	return out.Bytes()
}

type coverEntry struct {
	data    []byte
	expires time.Time
}
type coverCache struct {
	sync.Mutex
	entries map[string]coverEntry
	size    int
}

func (c *coverCache) get(ctx context.Context, url string) []byte {
	c.Lock()
	entry, ok := c.entries[url]
	c.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.data
	}
	data := fetchCover(ctx, url)
	if ctx.Err() != nil {
		return nil
	}
	ttl := 30 * time.Minute
	if len(data) == 0 {
		ttl = time.Minute
	}
	c.Lock()
	defer c.Unlock()
	if old, ok := c.entries[url]; ok {
		if time.Now().Before(old.expires) {
			return old.data
		}
		c.size -= len(old.data)
		delete(c.entries, url)
	}
	for len(c.entries) >= 128 || c.size+len(data) > 16<<20 {
		var first string
		for k, v := range c.entries {
			if first == "" || v.expires.Before(c.entries[first].expires) {
				first = k
			}
		}
		c.size -= len(c.entries[first].data)
		delete(c.entries, first)
	}
	c.entries[url] = coverEntry{data, time.Now().Add(ttl)}
	c.size += len(data)
	return data
}

func fetchCover(ctx context.Context, url string) []byte {
	if !validDiscoveryURL(url) {
		return nil
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "image/jpeg")
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != 200 || err != nil || typ != "image/jpeg" || res.ContentLength > 4<<20 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return nil
	}
	return cleanCover(raw)
}

// 每份私有目录快照中的所有海报共用一个解码上限。
// 即使启用了远程审核服务，也只使用本地替代封面。
func privatePoster(root *os.Root) func(*item, string, int64, int64) {
	if root == nil {
		return nil
	}
	gate := make(chan struct{}, 2)
	return func(x *item, code string, size, modified int64) {
		if x.poster != nil || x.details.Poster != "" || code == "" || planCode(code) != code {
			return
		}
		name := code + ".jpg"
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 || info.Size() == 0 {
			return
		}
		match := x.details.matchesImport
		x.details.Poster = "/api/v1/poster/" + x.ID
		x.poster = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if !privateReview(r) || r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.URL.RawQuery != "" || r.URL.ForceQuery {
				w.WriteHeader(403)
				return
			}
			select {
			case gate <- struct{}{}:
				defer func() { <-gate }()
			case <-r.Context().Done():
				return
			}
			if !match(size, modified) {
				w.WriteHeader(404)
				return
			}
			data := cleanCover(sidecar(root, name, 4<<20))
			if len(data) == 0 {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(data)
		}
	}
}

// 只允许发行页作品链接内的固定图片服务，不根据本地片单构造外部查询。
var publisherJPEG = regexp.MustCompile(`^https://cdn[.]up-timely[.]com/image/[0-9]{1,5}/content/[0-9]{1,12}/[A-Za-z0-9_-]{8,128}[.]jpg$`)

type publisherArtwork struct{ busy atomic.Bool }

type coverPick struct {
	code  string
	first int64
	plot  bool
}

// 与首页最近发现一致，每批以最新导入时间为准，批内优先带简介的作品。
func orderCovers(picks []coverPick) {
	for i := 0; i < len(picks); {
		end := i + 1
		for end < len(picks) && picks[i].first-picks[end].first < 60000 {
			end++
		}
		batch := picks[i:end]
		sort.SliceStable(batch, func(a, b int) bool { return batch[a].plot && !batch[b].plot })
		i = end
	}
}
func (a *publisherArtwork) start(db *sql.DB, root *os.Root, art map[string]string) {
	if !a.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.busy.Store(false)
		rows, err := db.Query(`SELECT c.code,coalesce(i.first_at,0),coalesce(length(json_extract(f.features,'$.plot')),0)>0
 FROM candidates c LEFT JOIN candidate_features f ON c.id=f.candidate
 LEFT JOIN (SELECT candidate,min(at) first_at FROM candidate_events WHERE action='import' GROUP BY candidate) i ON i.candidate=c.id
 WHERE c.status='pending' AND json_extract(f.features,'$.publisherTitle') IS NULL ORDER BY i.first_at DESC,c.id DESC`)
		if err != nil {
			return
		}
		var codes []coverPick
		for rows.Next() {
			var code string
			var first int64
			var plot bool
			if rows.Scan(&code, &first, &plot) != nil {
				rows.Close()
				return
			}
			if publicCode.MatchString(code) && publisherJPEG.MatchString(art[code]) {
				if _, e := root.Lstat(code + ".jpg"); errors.Is(e, os.ErrNotExist) {
					codes = append(codes, coverPick{code, first, plot})
				}
			}
		}
		rows.Close()
		if rows.Err() != nil {
			return
		}
		orderCovers(codes)
		for i, pick := range codes {
			code := pick.code
			if i >= 96 {
				return
			}
			if i > 0 {
				time.Sleep(3 * time.Second)
			}
			err = fetchValidatedDocument(context.Background(), art[code], []string{"image/jpeg"}, func(raw []byte) error {
				return savePublisherJPEG(root, code, raw)
			}, true)
			if err == discoveryIssue("restricted") || err == discoveryIssue("limited") {
				return
			}
		}
	}()
}
func savePublisherJPEG(root *os.Root, code string, raw []byte) error {
	if !publicCode.MatchString(code) {
		return errDiscovery
	}
	data := cleanCover(raw)
	if len(data) == 0 {
		return errDiscovery
	}
	tmp := ".cover-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	closed := f.Close()
	if err != nil || closed != nil {
		return errDiscovery
	}
	return root.Link(tmp, code+".jpg")
}
