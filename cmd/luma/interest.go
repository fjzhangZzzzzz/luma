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
// preview_window 的 0 行标记本库已开始预演，正数只记录本轮主动新增的想看。
// 不读取或写入派发表，切换预演范围时清空上轮记录。
type previewLimits struct {
	NewOnly  bool            `json:"newOnly"`
	Added    json.RawMessage `json:"added"`
	Tasks    int64           `json:"tasks"`
	Bytes    int64           `json:"bytes"`
	Parallel int64           `json:"parallel"`
	Version  int64           `json:"version"`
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
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		if r.Method == "GET" {
			if err := tx.QueryRow("SELECT tasks,bytes,parallel,version FROM preview_limits WHERE id=1").Scan(&v.Tasks, &v.Bytes, &v.Parallel, &v.Version); err != nil {
				w.WriteHeader(500)
				return
			}
		} else {
			if !localJSONPost(r) {
				w.WriteHeader(403)
				return
			}
			var mode bool
			fields := map[string]any{"newOnly": &mode, "tasks": &v.Tasks, "bytes": &v.Bytes, "parallel": &v.Parallel, "version": &v.Version}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
			valid := advisorObject(d, fields)
			_, unchanged := fields["newOnly"]
			delete(fields, "newOnly")
			if !valid || len(fields) != 0 || d.Decode(new(any)) != io.EOF || v.Version < 0 || v.Tasks < 0 || v.Bytes < 0 || v.Parallel < 0 || max(v.Tasks, v.Bytes, v.Parallel) > (1<<53)-1 {
				w.WriteHeader(400)
				return
			}
			res, err := tx.Exec("UPDATE preview_limits SET tasks=?,bytes=?,parallel=?,version=version+1 WHERE id=1 AND version=?", v.Tasks, v.Bytes, v.Parallel, v.Version)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				w.WriteHeader(409)
				return
			}
			v.Version++
			if !unchanged {
				if mode {
					_, err = tx.Exec("INSERT OR IGNORE INTO preview_window VALUES(0)")
				} else {
					_, err = tx.Exec("DELETE FROM preview_window")
				}
				if err != nil {
					w.WriteHeader(500)
					return
				}
			}
		}
		var added string
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM preview_window WHERE candidate=0),json_group_array(candidate) FROM preview_window WHERE candidate>0").Scan(&v.NewOnly, &added); err != nil || tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		v.Added = json.RawMessage(added)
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
		var undo bool
		fields := map[string]any{"undo": &undo, "scope": &v.Scope, "id": &id, "choice": &v.Choice, "version": &v.Version}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		valid := advisorObject(d, fields)
		delete(fields, "scope")
		delete(fields, "undo")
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
		if v.Choice != "want" || undo {
			_, err = tx.Exec("DELETE FROM preview_window WHERE candidate=?", id)
		} else {
			_, err = tx.Exec("INSERT OR IGNORE INTO preview_window SELECT ? WHERE EXISTS(SELECT 1 FROM preview_window WHERE candidate=0) AND NOT EXISTS(SELECT 1 FROM candidate_interest WHERE candidate=? AND choice='want')", id, id)
		}
		if err != nil {
			w.WriteHeader(500)
			return
		}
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
