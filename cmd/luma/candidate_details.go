package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// This handler is mounted only on the local review UI, never on paired
// devices or the remote Web listener. Reading details never contacts a model.
func candidateDetails(db *sql.DB, next http.Handler, endpoint, model, key string, quota int) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", next)
	gate := make(chan struct{}, 1)
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		host, _, e := net.SplitHostPort(r.RemoteAddr)
		if e != nil || !net.ParseIP(host).IsLoopback() || r.Host != "127.0.0.1:18096" || r.URL.RawQuery != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			w.WriteHeader(403)
			return
		}
		post := r.Method == "POST"
		if post {
			if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://127.0.0.1:18096" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(403)
				return
			}
			var confirm bool
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
			if !advisorObject(d, map[string]any{"confirm": &confirm}) || !confirm || d.Decode(new(any)) != io.EOF {
				w.WriteHeader(400)
				return
			}
			select {
			case gate <- struct{}{}:
				defer func() { <-gate }()
			default:
				w.WriteHeader(429)
				return
			}
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("id") {
			w.WriteHeader(404)
			return
		}
		var encoded, status string
		ctx := r.Context()
		err = db.QueryRowContext(ctx, "SELECT coalesce(f.features,'{}'),c.status FROM candidates c LEFT JOIN candidate_features f ON f.candidate=c.id WHERE c.id=?", id).Scan(&encoded, &status)
		if err == sql.ErrNoRows {
			w.WriteHeader(404)
			return
		}
		var data struct {
			candidateFeatures
			Translation  string `json:"translatedPlot,omitempty"`
			CanTranslate bool   `json:"canTranslate"`
		}
		if err != nil || json.Unmarshal([]byte(encoded), &data.candidateFeatures) != nil {
			w.WriteHeader(500)
			return
		}
		plot := strings.TrimSpace(data.Plot)
		if endpoint != "" && needsTranslation(plot) {
			items := []item{{details: metadata{Plot: plot}}}
			if translateCatalog(ctx, db, items, endpoint, model, "", 0) != nil {
				w.WriteHeader(500)
				return
			}
			if items[0].details.OriginalPlot != "" {
				data.Translation = items[0].details.Plot
			}
			data.CanTranslate = status == "pending" && quota > 0 && data.Translation == ""
			if post && data.CanTranslate {
				if _, err = db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS candidate_translation_calls(at INTEGER NOT NULL)"); err != nil {
					w.WriteHeader(500)
					return
				}
				if _, err = db.ExecContext(ctx, "DELETE FROM candidate_translation_calls WHERE at<=unixepoch()-3600"); err != nil {
					w.WriteHeader(500)
					return
				}
				result, e := db.ExecContext(ctx, "INSERT INTO candidate_translation_calls SELECT unixepoch() WHERE (SELECT count(*) FROM candidate_translation_calls)<? AND EXISTS(SELECT 1 FROM candidates WHERE id=? AND status='pending')", quota, id)
				if e != nil {
					w.WriteHeader(500)
					return
				}
				if n, e := result.RowsAffected(); e != nil || n != 1 {
					w.WriteHeader(429)
					return
				}
				if translateCatalog(ctx, db, items, endpoint, model, key, 1) != nil {
					w.WriteHeader(502)
					return
				}
				data.Translation = items[0].details.Plot
				data.CanTranslate = false
			}
		}
		if post && data.Translation == "" {
			w.WriteHeader(409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(data)
	}
	mux.HandleFunc("GET /api/v1/candidate-details/{id}", serve)
	mux.HandleFunc("POST /api/v1/candidate-details/{id}/translate", serve)
	return mux
}
