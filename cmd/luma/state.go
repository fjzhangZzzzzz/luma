package main

import (
	"database/sql"
	"encoding/json"
	"io"
	_ "modernc.org/sqlite"
	"net/http"
	"time"
)

type state struct {
	Favorite bool    `json:"favorite"`
	Rating   string  `json:"rating"`
	Reason   string  `json:"reason"`
	T        float64 `json:"t"`
	D        float64 `json:"d"`
	At       int64   `json:"at"`
}

func openStore(file string, items []item) (*sql.DB, error) {
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = indexLibrary(db, items); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func indexLibrary(db *sql.DB, items []item) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS media(
 id TEXT PRIMARY KEY, name TEXT NOT NULL, source TEXT NOT NULL,
 favorite INTEGER NOT NULL DEFAULT 0, rating TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
 position REAL NOT NULL DEFAULT 0,duration REAL NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS work_favorites(work TEXT PRIMARY KEY, favorite INTEGER NOT NULL);
 CREATE TEMP TABLE IF NOT EXISTS active(id TEXT PRIMARY KEY, work TEXT); DELETE FROM temp.active;`)
	if err != nil {
		return err
	}
	for _, x := range items {
		if _, err = tx.Exec("INSERT INTO active VALUES(?,NULLIF(?,''))", x.ID, workID(x.details)); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO media(id,name,source) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,source=excluded.source", x.ID, x.Name, x.Source); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT OR IGNORE INTO work_favorites SELECT work,MAX(favorite) FROM media JOIN active USING(id) WHERE work IS NOT NULL GROUP BY work`); err != nil {
		return err
	}
	return tx.Commit()
}

func readStates(db *sql.DB) (map[string]state, error) {
	rows, e := db.Query("SELECT id,COALESCE(w.favorite,media.favorite),rating,reason,position,duration,updated FROM media JOIN active USING(id) LEFT JOIN work_favorites w USING(work)")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := map[string]state{}
	for rows.Next() {
		var id string
		var s state
		if e = rows.Scan(&id, &s.Favorite, &s.Rating, &s.Reason, &s.T, &s.D, &s.At); e != nil {
			return nil, e
		}
		result[id] = s
	}
	return result, rows.Err()
}

func stateAPI(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("GET /api/v1/state", func(w http.ResponseWriter, r *http.Request) {
		m, e := readStates(db)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("POST /api/v1/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != "http://127.0.0.1:18096" {
			w.WriteHeader(403)
			return
		}
		var v struct {
			Action, ID string
			state
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF {
			w.WriteHeader(400)
			return
		}
		var res sql.Result
		var err error
		const scope = " WHERE id=? AND id IN (SELECT id FROM active)"
		switch v.Action {
		case "favorite":
			res, err = db.Exec("UPDATE work_favorites SET favorite=? WHERE work=(SELECT work FROM active WHERE id=?)", v.Favorite, v.ID)
			if err == nil {
				if n, _ := res.RowsAffected(); n == 0 {
					res, err = db.Exec("UPDATE media SET favorite=?"+scope, v.Favorite, v.ID)
				}
			}
		case "rating", "rating-only", "reason-only":
			if v.Rating != "" && v.Rating != "like" && v.Rating != "dislike" {
				w.WriteHeader(400)
				return
			}
			if v.Action == "rating-only" {
				res, err = db.Exec("UPDATE media SET rating=?"+scope, v.Rating, v.ID)
				break
			}
			switch v.Reason {
			case "", "cast", "story", "theme", "quality", "subtitles", "duplicate":
			default:
				w.WriteHeader(400)
				return
			}
			if v.Action == "reason-only" {
				res, err = db.Exec("UPDATE media SET reason=?"+scope, v.Reason, v.ID)
				break
			}
			res, err = db.Exec("UPDATE media SET rating=?,reason=?"+scope, v.Rating, v.Reason, v.ID)
		case "progress":
			if v.T < 0 || v.T > 604800 || (v.D != 0 && v.D < v.T) || v.D > 604800 {
				w.WriteHeader(400)
				return
			}
			res, err = db.Exec("UPDATE media SET position=?,duration=?,updated=?"+scope, v.T, v.D, time.Now().UnixMilli(), v.ID)
		case "clear":
			res, err = db.Exec("UPDATE media SET position=0,duration=0,updated=0 WHERE id IN (SELECT id FROM active)")
		default:
			w.WriteHeader(400)
			return
		}
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 && v.Action != "clear" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(204)
	})
}
