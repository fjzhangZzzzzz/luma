package main

import (
	"bytes"
	"database/sql"
	"image/jpeg"
	"net/http"
	"os"
	"strconv"
)

// Mount only on the loopback review handler. A feed cannot supply a path or URL.
func candidateCovers(db *sql.DB, root *os.Root, next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library" && privateReview(r) {
			w.Header().Set("X-Luma-Candidate-Covers", "1")
		}
		next.ServeHTTP(w, r)
	})
	gate := make(chan struct{}, 2)
	mux.HandleFunc("GET /api/v1/candidate-cover/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !privateReview(r) || r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
			w.WriteHeader(403)
			return
		}
		id, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var code string
		if e != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("id") || db.QueryRowContext(r.Context(), "SELECT code FROM candidates WHERE id=?", id).Scan(&code) != nil || code == "" || planCode(code) != code {
			w.WriteHeader(404)
			return
		}
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-r.Context().Done():
			return
		}
		raw := sidecar(root, code+".jpg", 4<<20)
		cfg, e := jpeg.DecodeConfig(bytes.NewReader(raw))
		if e != nil || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 6000000 {
			w.WriteHeader(404)
			return
		}
		img, e := jpeg.Decode(bytes.NewReader(raw))
		if e != nil {
			w.WriteHeader(404)
			return
		}
		// Re-encode pixels only. Do not transmit EXIF, comments or appended bytes.
		w.Header().Set("Content-Type", "image/jpeg")
		jpeg.Encode(w, img, &jpeg.Options{Quality: 88})
	})
	return mux
}
