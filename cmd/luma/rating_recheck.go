package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
)

func registerRatingRecheck(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("/api/v1/review/recheck", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var ids []int64
		var rule string
		var rules ratingRules
		fields := map[string]any{"ids": &ids, "rule": &rule}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || len(ids) == 0 || len(ids) > 200 || rules.Set(rule) != nil {
			w.WriteHeader(400)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		for _, id := range ids {
			var code, raw string
			err = tx.QueryRow(`SELECT c.code,f.features FROM candidates c JOIN candidate_features f ON f.candidate=c.id
 WHERE c.id=? AND c.status='pending' AND c.height BETWEEN 720 AND 1079 AND c.classic=0 AND c.qualified=0`, id).Scan(&code, &raw)
			if err == sql.ErrNoRows {
				w.WriteHeader(409)
				return
			}
			var f candidateFeatures
			if err != nil || json.Unmarshal([]byte(raw), &f) != nil || qualifyRating(tx, code, f.Ratings, rules) != nil {
				w.WriteHeader(500)
				return
			}
			var matched bool
			if tx.QueryRow("SELECT qualified FROM candidates WHERE id=?", id).Scan(&matched) != nil {
				w.WriteHeader(500)
				return
			}
			if !matched {
				w.WriteHeader(409)
				return
			}
		}
		if tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	})
}
