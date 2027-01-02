package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type stagedCopy struct {
	id, version   int64
	media, target string
}

func stagingImport(next http.Handler, db *sql.DB, source *previewSource, library *os.Root, maxBytes int64, refresh func() bool) http.Handler {
	var busy atomic.Bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/staging/import" {
			if r.URL.Path == "/api/v1/library" && localAdminRequest(r) {
				if source.scraper != nil {
					w.Header().Set("X-Luma-Staging-Scraper", "Javinizer")
				}
				w.Header().Set("X-Luma-Staging-Import", "1")
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var v stagedCopy
		var confirm bool
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		fields := map[string]any{"id": &v.id, "mediaId": &v.media, "target": &v.target, "version": &v.version, "confirm": &confirm}
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || !confirm || v.id <= 0 || v.version <= 0 || v.media == "" || !video(v.target) || !filepath.IsLocal(v.target) || strings.HasPrefix(v.target, ".") {
			w.WriteHeader(400)
			return
		}
		if !busy.CompareAndSwap(false, true) {
			w.WriteHeader(409)
			return
		}
		defer busy.Store(false)
		code := v.publish(r.Context(), db, source, library, maxBytes)
		if code == 204 && !refresh() {
			code = 202
		}
		w.WriteHeader(code)
	})
}

// 即使文件已消失，也要拒绝曾经编入索引的路径。
// 否则复用 ID 会把访客权限和播放进度转移到无关内容上。
const canImport = `SELECT 1 FROM dispatch_outbox d JOIN candidates c ON c.id=d.candidate
 JOIN preview_decisions p ON p.candidate=d.candidate
 WHERE d.candidate=? AND c.status='approved' AND d.status='accepted'
 AND d.target=? AND p.media_id=? AND p.version=? AND p.decision='keep'
 AND NOT EXISTS(SELECT 1 FROM media WHERE id=? OR name=d.target COLLATE NOCASE)
 AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='staged-import')`

func (v stagedCopy) publish(ctx context.Context, db *sql.DB, source *previewSource, library *os.Root, maxBytes int64) int {
	mediaID := identify("Local", library.Name(), v.target)
	args := []any{v.id, v.target, v.media, v.version, mediaID}
	var one int
	if err := db.QueryRowContext(ctx, canImport, args...).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 409
		}
		return 500
	}
	// 115 可能在下载过程中预先显示完整大小，因此必须同时核对回执和文件。
	if source.completed != nil && !source.completed(ctx, db, v.id) {
		return http.StatusPreconditionFailed
	}
	if _, err := library.Lstat(v.target); !errors.Is(err, os.ErrNotExist) {
		return 409
	}
	// 先验证刮削结果，避免资料缺失时传输整部影片。
	var sidecar, pending string
	var raw []byte
	prepare := func() int {
		if source.scraper != nil {
			var code string
			if db.QueryRowContext(ctx, "SELECT code FROM candidates WHERE id=?", v.id).Scan(&code) != nil || code == "" || feedCode.FindString(code) != code || strings.TrimSuffix(v.target, filepath.Ext(v.target)) != code {
				return 409
			}
			sidecar = code + ".nfo"
			if _, err := library.Lstat(sidecar); !errors.Is(err, os.ErrNotExist) {
				return 409
			}
			var err error
			raw, err = source.scraper.run(ctx, code)
			if err != nil {
				return http.StatusFailedDependency
			}
		}
		return 0
	}
	var src io.ReadCloser
	var size int64
	var unchanged func() bool
	if stage := source.root; stage != nil {
		info, key := stagedInfo(stage, v.target)
		if info == nil || key != v.media {
			return 409
		}
		if info.Size() > maxBytes {
			return 413
		}
		if status := prepare(); status != 0 {
			return status
		}
		file, err := stage.Open(v.target)
		if err != nil {
			return 409
		}
		src = file
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) {
			file.Close()
			return 409
		}

		size = info.Size()
		unchanged = func() bool {
			current, key := stagedInfo(stage, v.target)
			return current != nil && key == v.media && os.SameFile(info, current)
		}
	} else {
		var name string
		if db.QueryRowContext(ctx, `SELECT filename FROM staged_targets WHERE candidate=? AND (scope='' OR scope=?)`, v.id, source.scope()).Scan(&name) != nil {
			return 409
		}
		var stream string
		files, err := source.snapshot(ctx, db, v.id, func(id, url string, n int64) {
			if id == v.media {
				stream = url
				size = n
			}
		})
		if err != nil {
			return 502
		}
		if files[name].ID != v.media || stream == "" || size <= 0 {
			return 409
		}
		if size > maxBytes {
			return 413
		}
		if status := prepare(); status != 0 {
			return status
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 4*time.Hour)
		defer cancel()
		req, err := http.NewRequestWithContext(fetchCtx, "GET", stream, nil)
		if err != nil {
			return 502
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			return 502
		}
		if resp.StatusCode != 200 || resp.ContentLength != size || resp.Header.Get("Content-Encoding") != "" {
			resp.Body.Close()
			return 502
		}
		src = resp.Body
		unchanged = func() bool {
			fresh, e := source.snapshot(ctx, db, v.id)
			return e == nil && fresh[name].ID == v.media
		}
	}
	defer src.Close()
	// 临时文件名不能编入索引。若写入不完整、操作取消或前置条件不满足，
	// 源文件和已有目标文件均保持不变。
	tmp := ".luma-" + rand.Text() + ".part"
	out, err := library.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 500
	}
	defer library.Remove(tmp)
	defer out.Close()
	// 在同一次复制中计算摘要，发布前只核对受理时冻结的依据。
	var receipt, sourceID, expected string
	if err = db.QueryRowContext(ctx, `SELECT d.request_id,d.source_id,coalesce(o.sha256,'') FROM dispatch_outbox d LEFT JOIN offline_digests o USING(candidate) WHERE d.candidate=?`, v.id).Scan(&receipt, &sourceID, &expected); err != nil {
		return 500
	}
	var dst io.Writer = out
	digest := sha256.New()
	verified := strings.HasPrefix(receipt, "verified:")
	if verified || expected != "" {
		dst = io.MultiWriter(out, digest)
	}
	for left := size; left > 0; {
		if ctx.Err() != nil {
			return 409
		}
		n, err := io.CopyN(dst, src, min(left, 4<<20))
		if err != nil {
			return 500
		}
		left -= n
	}
	actual := hex.EncodeToString(digest.Sum(nil))
	if (expected != "" && actual != expected) || (verified && receipt != "verified:"+identify(sourceID, v.target, actual)) {
		return 422
	}
	if out.Sync() != nil || out.Close() != nil {
		return 500
	}
	if source.root == nil && !unchanged() {
		return 409
	}
	if source.scraper != nil {
		pending = tmp + ".nfo.part"
		f, err := library.OpenFile(pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return 500
		}
		defer library.Remove(pending)
		_, err = f.Write(raw)
		syncErr := f.Sync()
		if f.Close() != nil || err != nil || syncErr != nil {
			return 500
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 500
	}
	defer tx.Rollback()
	// 在同一 SQLite 写事务中复核审批并插入审计事件。
	params := append([]any{v.id, time.Now().UnixMilli()}, args...)
	result, err := tx.ExecContext(ctx, `INSERT INTO candidate_events(candidate,action,status,at)
 SELECT ?,'staged-import','approved',? WHERE EXISTS (`+canImport+`)`, params...)
	if err != nil {
		return 500
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return 409
	}
	stamp, err := library.Lstat(tmp)
	if err != nil || !stamp.Mode().IsRegular() || stamp.Size() != size {
		return 500
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO import_evidence(media_id,candidate,bytes,modified) VALUES(?,?,?,?)`, mediaID, v.id, stamp.Size(), stamp.ModTime().UnixNano()); err != nil {
		return 500
	}
	if (source.root != nil && !unchanged()) || ctx.Err() != nil {
		return 409
	}
	if pending != "" {
		if status := publishCopy(library, pending, sidecar); status != 204 {
			return status
		}
	}
	if code := publishCopy(library, tmp, v.target); code != 204 {
		if pending != "" {
			a, e := library.Lstat(pending)
			b, f := library.Lstat(sidecar)
			if e == nil && f == nil && os.SameFile(a, b) {
				library.Remove(sidecar)
			}
		}
		return code
	}
	// 不得回滚已发布的文件。崩溃后可凭文件的存在防止重放。
	if tx.Commit() != nil {
		return 202
	}
	return 204
}

func publishCopy(library *os.Root, tmp, target string) int {
	// 使用可信且稳定的本地目录。只为已完成的私有副本创建硬链接，
	// 不得链接接收端的源文件。若目标已存在，链接创建会失败。
	dir, e := library.Stat(".")
	pathInfo, err := os.Stat(library.Name())
	if e != nil || err != nil || !os.SameFile(dir, pathInfo) {
		return 409
	}
	if err := os.Link(filepath.Join(library.Name(), tmp), filepath.Join(library.Name(), target)); err != nil {
		if errors.Is(err, os.ErrExist) {
			return 409
		}
		return 500
	}
	return 204
}
