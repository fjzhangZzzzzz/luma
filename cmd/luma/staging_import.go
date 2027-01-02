package main

import (
	"context"
	"crypto/rand"
	"database/sql"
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

// Reject previously indexed paths even if the file disappeared. Reusing an ID
// would otherwise transfer guest permissions and progress to unrelated bytes.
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
	if _, err := library.Lstat(v.target); !errors.Is(err, os.ErrNotExist) {
		return 409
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
	// The temporary name cannot be indexed. A short write, cancellation or
	// failed precondition leaves the source and any existing target intact.
	tmp := ".luma-" + rand.Text() + ".part"
	out, err := library.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 500
	}
	defer library.Remove(tmp)
	defer out.Close()
	for left := size; left > 0; {
		if ctx.Err() != nil {
			return 409
		}
		n, err := io.CopyN(out, src, min(left, 4<<20))
		if err != nil {
			return 500
		}
		left -= n
	}
	if out.Sync() != nil || out.Close() != nil {
		return 500
	}
	if source.root == nil && !unchanged() {
		return 409
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 500
	}
	defer tx.Rollback()
	// Re-check approval and insert the audit event within a single SQLite write.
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
	if code := publishCopy(library, tmp, v.target); code != 204 {
		return code
	}
	// Never undo a published file. After a crash its presence prevents replay.
	if tx.Commit() != nil {
		return 202
	}
	return 204
}

func publishCopy(library *os.Root, tmp, target string) int {
	// Use a trusted, stable local directory. Only the completed private copy
	// is linked, never the receiver's source. Link fails if a target appeared.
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
