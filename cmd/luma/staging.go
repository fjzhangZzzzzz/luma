package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type stagedMedia struct {
	MediaID string `json:"mediaId"`
	previewDecision
}

func openStaging(dir string, libraries ...string) (*os.Root, error) {
	resolve := func(p string) (string, error) {
		a, e := filepath.Abs(p)
		if e != nil {
			return "", e
		}
		return filepath.EvalSymlinks(a)
	}
	stage, e := resolve(dir)
	if e != nil {
		return nil, e
	}
	contains := func(a, b string) bool {
		rel, err := filepath.Rel(a, b)
		return err == nil && filepath.IsLocal(rel)
	}
	for _, library := range libraries {
		if library == "" {
			continue
		}
		other, err := resolve(library)
		if err != nil || contains(stage, other) || contains(other, stage) {
			return nil, os.ErrInvalid
		}
	}
	return os.OpenRoot(stage)
}

func stagedInfo(root *os.Root, name string) (os.FileInfo, string) {
	if !video(name) || strings.HasPrefix(name, ".") || !filepath.IsLocal(name) {
		return nil, ""
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, ""
	}
	stamp := fmt.Sprintf("%s/%d/%d", root.Name(), st.Size(), st.ModTime().UnixNano())
	return st, identify("Staging", stamp, name)
}
func stagingID(root *os.Root, name string) (string, bool) {
	st, id := stagedInfo(root, name)
	return id, st != nil
}

// Only installed on the loopback Web listener, after device and TLS handlers split.
func registerStaging(mux *http.ServeMux, db *sql.DB, root *os.Root) {
	mux.HandleFunc("POST /api/v1/staging/decision", decidePreview(db, root))
	mux.HandleFunc("GET /api/v1/staging/{candidate}/{media}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if !localAdminRequest(r) {
			w.WriteHeader(403)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("candidate"), 10, 64)
		if err != nil || id <= 0 {
			w.WriteHeader(404)
			return
		}
		var name string
		err = db.QueryRowContext(r.Context(), `SELECT d.target FROM dispatch_outbox d JOIN candidates c ON c.id=d.candidate
 WHERE d.candidate=? AND c.status='approved' AND d.status='accepted' AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='staged-import')`, id).Scan(&name)
		if err != nil {
			w.WriteHeader(404)
			return
		}
		info, key := stagedInfo(root, name)
		if info == nil || key != r.PathValue("media") {
			w.WriteHeader(404)
			return
		}
		f, err := root.Open(name)
		if err != nil {
			w.WriteHeader(404)
			return
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
			w.WriteHeader(409)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		switch strings.ToLower(filepath.Ext(name)) {
		case ".mp4", ".m4v":
			w.Header().Set("Content-Type", "video/mp4")
		case ".webm":
			w.Header().Set("Content-Type", "video/webm")
		case ".mkv":
			w.Header().Set("Content-Type", "video/x-matroska")
		case ".mov":
			w.Header().Set("Content-Type", "video/quicktime")
		}
		http.ServeContent(w, r, name, info.ModTime(), f)
	})
}
