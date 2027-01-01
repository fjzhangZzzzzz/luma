package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

type reviewActors struct {
	Actors  []string `json:"actors"`
	Version int64    `json:"version"`
}

func privateReview(r *http.Request) bool {
	_, guest := guestFrom(r)
	return !guest && r.Context().Value(insightsAdmin{}) == true && localAdminRequest(r)
}

func readReviewActors(db *sql.DB) (reviewActors, error) {
	var out reviewActors
	var data string
	err := db.QueryRow("SELECT actors,version FROM review_actors WHERE id=1").Scan(&data, &out.Version)
	if err == nil {
		err = json.Unmarshal([]byte(data), &out.Actors)
	}
	return out, err
}

func registerReviewActors(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("/api/v1/review/actors", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) {
			w.WriteHeader(403)
			return
		}
		if r.Method == "GET" {
			v, e := readReviewActors(db)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
			return
		}
		if !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var v reviewActors
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
		if e != nil || !utf8.Valid(raw) {
			w.WriteHeader(400)
			return
		}
		d := json.NewDecoder(strings.NewReader(string(raw)))
		fields := map[string]any{"actors": &v.Actors, "version": &v.Version}
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || len(v.Actors) > 100 || v.Version < 0 {
			w.WriteHeader(400)
			return
		}
		seen := map[string]bool{}
		for i, s := range v.Actors {
			s = strings.TrimSpace(s)
			k := strings.ToLower(s)
			if s == "" || len(s) > 128 || strings.IndexFunc(s, unicode.IsControl) >= 0 || seen[k] {
				w.WriteHeader(400)
				return
			}
			seen[k] = true
			v.Actors[i] = s
		}
		names, _ := json.Marshal(v.Actors)
		result, err := db.ExecContext(r.Context(), "UPDATE review_actors SET actors=?,version=version+1 WHERE id=1 AND version=?", string(names), v.Version)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			w.WriteHeader(409)
			return
		}
		w.WriteHeader(204)
	})
}

// Break ties only. Center ratings on the midpoint of the 0–10 scale,
// discount sparse samples, and give each reporting source equal weight.
func ratingTieBreak(ratings candidateRatings) float64 {
	var total float64
	var n int
	for _, r := range ratings {
		if r.Votes == nil || *r.Votes <= 0 {
			continue
		}
		votes := float64(*r.Votes)
		total += (r.Score - 5) * votes / (votes + 20)
		n++
	}
	return total / float64(max(1, n))
}
