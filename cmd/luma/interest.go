package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
)

type candidateInterest struct {
	Choice  string `json:"choice"`
	Version int64  `json:"version"`
}

func registerInterest(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("/api/v1/review/interest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var id int64
		var v candidateInterest
		fields := map[string]any{"id": &id, "choice": &v.Choice, "version": &v.Version}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || id <= 0 || v.Version < 0 || (v.Choice != "want" && v.Choice != "skip" && v.Choice != "") {
			w.WriteHeader(400)
			return
		}
		result, err := db.ExecContext(r.Context(), `INSERT INTO candidate_interest(candidate,choice,version)
 SELECT c.id,?,?+1 FROM candidates c WHERE c.id=? AND c.status='pending'
 AND coalesce((SELECT version FROM candidate_interest WHERE candidate=c.id),0)=?
 ON CONFLICT(candidate) DO UPDATE SET choice=excluded.choice,version=excluded.version`, v.Choice, v.Version, id, v.Version)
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

func readInterests(db *sql.DB) (map[int64]candidateInterest, error) {
	rows, err := db.Query(`SELECT i.candidate,i.choice,i.version FROM candidate_interest i
 JOIN candidates c ON c.id=i.candidate WHERE c.status='pending'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]candidateInterest{}
	for rows.Next() {
		var id int64
		var v candidateInterest
		if err = rows.Scan(&id, &v.Choice, &v.Version); err != nil {
			return nil, err
		}
		result[id] = v
	}
	return result, rows.Err()
}
