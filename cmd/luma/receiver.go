package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

type delivery struct {
	dispatchPayload
	Bytes       int64  `json:"bytes"`
	SHA         string `json:"sha256"`
	url         string
	filename    string
	expectedSHA string
	folder      string
	videoBytes  int64
}

type receiver struct {
	versions   []planVersion
	files      map[string]delivery
	stage      *os.Root
	busy       atomic.Bool
	budget     offlineBudget
	cloud      *previewSource
	writeToken string
}

var deliveryHash = regexp.MustCompile("^[0-9a-f]{64}$")

func newReceiver(file string, stage *os.Root, budget int64) (*receiver, error) {
	if stage == nil || budget <= 0 {
		return nil, os.ErrInvalid
	}
	return loadReceiver(file, &receiver{stage: stage}, budget)
}

func loadReceiver(file string, x *receiver, budget int64) (*receiver, error) {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, os.ErrInvalid
	}
	defer f.Close()
	return decodeReceiver(f, x, budget)
}
func decodeReceiver(f io.Reader, x *receiver, budget int64) (*receiver, error) {
	d := json.NewDecoder(io.LimitReader(f, (4<<20)+1))
	if t, e := d.Token(); e != nil || t != json.Delim('[') {
		return nil, os.ErrInvalid
	}
	x.files = map[string]delivery{}
	urls := map[string]bool{}
	names := map[string]bool{}
	for d.More() {
		var v delivery
		var magnet, direct string
		var height int
		var subtitles bool
		fields := map[string]any{"sourceId": &v.SourceID, "target": &v.Target, "height": &height, "subtitles": &subtitles}
		if x.cloud != nil {
			fields["bytes"] = &v.Bytes
			fields["infoHash"] = &v.url
			fields["magnet"] = &magnet
			fields["httpsURL"] = &direct
			fields["sha256"] = &v.expectedSHA
			fields["deliveredName"] = &v.filename
			fields["deliveredFolder"] = &v.folder
			fields["videoBytes"] = &v.videoBytes
		} else {
			fields["bytes"] = &v.Bytes
			fields["sha256"] = &v.SHA
			fields["url"] = &v.url
		}
		if !advisorObject(d, fields) {
			return nil, os.ErrInvalid
		}
		if x.cloud != nil {
			if _, missing := fields["bytes"]; !missing && (v.Bytes <= 0 || v.Bytes > (1<<53)-1) {
				return nil, os.ErrInvalid
			}
			delete(fields, "bytes")
			_, missingMagnet := fields["magnet"]
			_, missingHash := fields["infoHash"]
			if _, missing := fields["sha256"]; !missing && (!deliveryHash.MatchString(v.expectedSHA) || v.Bytes <= 0) {
				return nil, os.ErrInvalid
			}
			delete(fields, "sha256")
			_, missingDirect := fields["httpsURL"]
			delete(fields, "httpsURL")
			if !missingDirect {
				if !missingMagnet || !missingHash || !validOfflineHTTPS(direct) || v.Bytes <= 0 {
					return nil, os.ErrInvalid
				}
				v.url = direct
				name := filepath.Base(direct)
				if v.filename != "" && v.filename != name {
					return nil, os.ErrInvalid
				}
				v.filename = name
			} else if missingMagnet == missingHash {
				return nil, os.ErrInvalid
			}
			delete(fields, "magnet")
			delete(fields, "infoHash")
			if !missingMagnet {
				v.url = magnetHash(magnet)
				if _, missing := fields["sourceId"]; missing {
					v.SourceID = identify("offline-source", "", v.url)
					delete(fields, "sourceId")
				}
			}
		}
		_, noHeight := fields["height"]
		_, noSubs := fields["subtitles"]
		if noHeight != noSubs {
			return nil, os.ErrInvalid
		}
		delete(fields, "height")
		delete(fields, "subtitles")
		delete(fields, "deliveredName")
		if x.cloud != nil {
			_, missingFolder := fields["deliveredFolder"]
			_, missingSize := fields["videoBytes"]
			if !missingFolder || !missingSize {
				if missingFolder || missingSize || direct != "" || v.videoBytes <= 0 || v.videoBytes > v.Bytes || v.filename == "" || !validPackageFolder(v.folder) || names[strings.ToLower(v.folder)] || strings.EqualFold(v.folder, v.filename) {
					return nil, os.ErrInvalid
				}
				names[strings.ToLower(v.folder)] = true
			}
			delete(fields, "deliveredFolder")
			delete(fields, "videoBytes")
		}
		if len(fields) != 0 {
			return nil, os.ErrInvalid
		}
		code := strings.TrimSuffix(v.Target, filepath.Ext(v.Target))
		if !sourceIDPattern.MatchString(v.SourceID) || code == "" || planCode(code) != code || !video(v.Target) || !filepath.IsLocal(v.Target) || urls[v.url] || x.files[v.SourceID].SourceID != "" {
			return nil, os.ErrInvalid
		}
		if x.cloud != nil {
			if budget <= 0 || (direct == "" && !infoHashPattern.MatchString(v.url)) {
				return nil, os.ErrInvalid
			}
			if v.filename == "" {
				v.filename = v.Target
			}
			if !video(v.filename) || !validRemoteSegment(v.filename) || !validSTRMPath(v.filename) || strings.HasPrefix(v.filename, ".") || !strings.EqualFold(filepath.Ext(v.filename), filepath.Ext(v.Target)) || names[strings.ToLower(v.filename)] {
				return nil, os.ErrInvalid
			}
			names[strings.ToLower(v.filename)] = true
			v.SHA = identify("openlist115", x.cloud.base+x.cloud.dir, fmt.Sprintf("%s/%s/%d", v.url, v.filename, v.Bytes))
			if v.folder != "" {
				v.SHA = identify("offline-package", v.SHA, fmt.Sprintf("%s/%d", v.folder, v.videoBytes))
			}
			if v.expectedSHA != "" {
				v.SHA = identify("offline-check", v.SHA, v.expectedSHA)
			}
			budget--
		} else {
			if !validDiscoveryURL(v.url) || !deliveryHash.MatchString(v.SHA) || v.Bytes <= 0 || v.Bytes > budget {
				return nil, os.ErrInvalid
			}
			budget -= v.Bytes
		}
		if !noHeight {
			p := planVersion{code, v.SourceID, strings.TrimPrefix(filepath.Ext(v.Target), "."), height, subtitles}
			if !p.valid() || strings.ToLower(p.Ext) != p.Ext {
				return nil, os.ErrInvalid
			}
			x.versions = append(x.versions, p)
		}
		x.files[v.SourceID] = v
		urls[v.url] = true
	}
	if len(x.versions) > 0 && len(x.versions) != len(x.files) {
		return nil, os.ErrInvalid
	}
	if t, e := d.Token(); e != nil || t != json.Delim(']') || d.Decode(new(any)) != io.EOF || len(x.files) == 0 {
		return nil, os.ErrInvalid
	}
	return x, nil
}

func (x *receiver) wrap(next http.Handler, db *sql.DB) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/receiver/refresh":
			x.refreshDelivery(w, r, db)
			return
		case "/api/v1/receiver/status":
			x.offlineStatus(w, r, db)
			return
		case "/api/v1/receiver":
			if !localAdminRequest(r) || r.Method != "GET" {
				w.WriteHeader(403)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			list := make([]delivery, 0, len(x.files))
			for _, v := range x.files {
				list = append(list, v)
			}
			json.NewEncoder(w).Encode(list)
			return
		case "/api/v1/dispatch":
			if r.Method == "POST" {
				w.Header().Set("Cache-Control", "no-store")
				if !localJSONPost(r) {
					w.WriteHeader(403)
					return
				}
				w.WriteHeader(x.receive(r, db))
				return
			}
			fallthrough
		case "/api/v1/library":
			if localAdminRequest(r) {
				mode := "verified"
				if x.cloud != nil {
					mode = "openlist115"
				}
				w.Header().Set("X-Luma-Receiver", mode)
				w.Header().Set("X-Luma-Dispatch", "1")
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (x *receiver) receive(r *http.Request, db *sql.DB) int {
	var v dispatchRequest
	if !v.decode(json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2048))) || !v.Confirm || v.ID <= 0 {
		return 400
	}
	source, ok := x.files[v.SourceID]
	if !ok || source.Target != v.Target || len(r.Header.Values("X-Luma-Expected-SHA256")) != 1 || r.Header.Get("X-Luma-Expected-SHA256") != source.SHA {
		return 409
	}
	if !x.busy.CompareAndSwap(false, true) {
		return 409
	}
	defer x.busy.Store(false)
	if x.cloud != nil {
		return x.submitOffline(r.Context(), db, v, source)
	}
	if _, err := x.stage.Lstat(v.Target); !errors.Is(err, os.ErrNotExist) {
		return 409
	}
	if !persistentDispatchDB(db) {
		return 500
	}
	if status := reserveDispatch(db, v, source.receipt()); status != 0 {
		return status
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Hour)
	defer cancel()
	if status := source.transfer(ctx, x.stage); status != 204 {
		return status
	}
	if !acceptDispatch(db, v.ID) {
		return 502
	}
	return 204
}

// 崩溃恢复只适用于操作员批准的这份具体内容。
// 外部 webhook 回执不得使用此命名空间。
func (v delivery) receipt() string { return "verified:" + identify(v.SourceID, v.Target, v.SHA) }
func (v delivery) transfer(ctx context.Context, stage *os.Root) int {
	req, err := http.NewRequestWithContext(ctx, "GET", v.url, nil)
	if err != nil {
		return 502
	}
	req.Header.Set("Accept-Encoding", "identity")
	c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 32 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return 502
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength >= 0 && res.ContentLength != v.Bytes {
		return 502
	}
	tmp := ".luma-" + rand.Text() + ".part"
	out, err := stage.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 409
	}
	defer stage.Remove(tmp)
	defer out.Close()
	h := sha256.New()
	n, err := io.CopyN(io.MultiWriter(out, h), res.Body, v.Bytes)
	if err != nil || n != v.Bytes || fmt.Sprintf("%x", h.Sum(nil)) != v.SHA {
		return 502
	}
	var extra [1]byte
	if n, e := res.Body.Read(extra[:]); n != 0 || e != io.EOF {
		return 502
	}
	if out.Sync() != nil || out.Close() != nil || ctx.Err() != nil {
		return 502
	}
	return publishCopy(stage, tmp, v.Target)
}

// 若在发布后、验收前崩溃，可在启动时完成数据库状态转换。
// 恢复过程不会发起网络请求或重试下载。
func (x *receiver) recoverPublished(db *sql.DB) error {
	if x.cloud != nil {
		return nil
	}
	for _, v := range x.files {
		var id int64
		err := db.QueryRow("SELECT candidate FROM dispatch_outbox WHERE status='unknown' AND request_id=? AND target=? AND source_id=?", v.receipt(), v.Target, v.SourceID).Scan(&id)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		info, _ := stagedInfo(x.stage, v.Target)
		if info == nil || info.Size() != v.Bytes {
			continue
		}
		f, err := x.stage.Open(v.Target)
		if err != nil {
			continue
		}
		h := sha256.New()
		n, e := io.CopyN(h, f, v.Bytes)
		f.Close()
		after, _ := stagedInfo(x.stage, v.Target)
		if e == nil && n == v.Bytes && after != nil && os.SameFile(info, after) && after.Size() == v.Bytes && after.ModTime().Equal(info.ModTime()) && fmt.Sprintf("%x", h.Sum(nil)) == v.SHA {
			if !acceptDispatch(db, id) {
				return os.ErrInvalid
			}
		}
	}
	return nil
}
