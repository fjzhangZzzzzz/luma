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

// 额度仅用于只读测算，与派发、授权目录和任务回执隔离。
type previewLimits struct {
	Tasks    int64 `json:"tasks"`
	Bytes    int64 `json:"bytes"`
	Parallel int64 `json:"parallel"`
	Version  int64 `json:"version"`
}

func registerInterest(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("/api/v1/review/preview-limits", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) {
			w.WriteHeader(403)
			return
		}
		var private bool
		if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='private_library')").Scan(&private); err != nil {
			w.WriteHeader(500)
			return
		}
		if !private {
			w.WriteHeader(404)
			return
		}
		var v previewLimits
		if r.Method == "GET" {
			if err := db.QueryRow("SELECT tasks,bytes,parallel,version FROM preview_limits WHERE id=1").Scan(&v.Tasks, &v.Bytes, &v.Parallel, &v.Version); err != nil {
				w.WriteHeader(500)
				return
			}
		} else {
			if !localJSONPost(r) {
				w.WriteHeader(403)
				return
			}
			fields := map[string]any{"tasks": &v.Tasks, "bytes": &v.Bytes, "parallel": &v.Parallel, "version": &v.Version}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
			if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || v.Version < 0 || v.Tasks < 0 || v.Bytes < 0 || v.Parallel < 0 || max(v.Tasks, v.Bytes, v.Parallel) > (1<<53)-1 {
				w.WriteHeader(400)
				return
			}
			res, err := db.Exec("UPDATE preview_limits SET tasks=?,bytes=?,parallel=?,version=version+1 WHERE id=1 AND version=?", v.Tasks, v.Bytes, v.Parallel, v.Version)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				w.WriteHeader(409)
				return
			}
			v.Version++
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	})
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
