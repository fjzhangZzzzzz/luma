package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
)

type candidateInterest struct {
	Scope   string `json:"scope,omitempty"`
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
		fields := map[string]any{"scope": &v.Scope, "id": &id, "choice": &v.Choice, "version": &v.Version}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		valid := advisorObject(d, fields)
		delete(fields, "scope")
		if !valid || len(fields) != 0 || (v.Scope != "" && (v.Choice == "" || (v.Scope != "cast" && v.Scope != "genre" && v.Scope != "item"))) || d.Decode(new(any)) != io.EOF || id <= 0 || v.Version < 0 || (v.Choice != "want" && v.Choice != "skip" && v.Choice != "") {
			w.WriteHeader(400)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		result, err := tx.ExecContext(r.Context(), `INSERT INTO candidate_interest(candidate,choice,version)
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
		if v.Scope == "" {
			_, err = tx.ExecContext(r.Context(), "DELETE FROM candidate_interest_scope WHERE candidate=?", id)
		} else {
			_, err = tx.ExecContext(r.Context(), `INSERT INTO candidate_interest_scope(candidate,version,scope) VALUES(?,?,?)
 ON CONFLICT(candidate) DO UPDATE SET version=excluded.version,scope=excluded.scope`, id, v.Version+1, v.Scope)
		}
		if err != nil || tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	})
}

func readInterests(db *sql.DB) (map[int64]candidateInterest, error) {
	rows, err := db.Query(`SELECT i.candidate,i.choice,i.version,coalesce(s.scope,'') FROM candidate_interest i
 LEFT JOIN candidate_interest_scope s ON s.candidate=i.candidate AND s.version=i.version
 JOIN candidates c ON c.id=i.candidate WHERE c.status='pending'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]candidateInterest{}
	for rows.Next() {
		var id int64
		var v candidateInterest
		if err = rows.Scan(&id, &v.Choice, &v.Version, &v.Scope); err != nil {
			return nil, err
		}
		result[id] = v
	}
	return result, rows.Err()
}
