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
	return openScopedStore(file, items, false)
}
func openScopedStore(file string, items []item, private bool) (*sql.DB, error) {
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = indexScopedLibrary(db, items, private); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func indexLibrary(db *sql.DB, items []item) error {
	return indexScopedLibrary(db, items, false)
}
func indexScopedLibrary(db *sql.DB, items []item, private bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkLibraryScope(tx, private); err != nil {
		return err
	}
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS media(
 id TEXT PRIMARY KEY, name TEXT NOT NULL, source TEXT NOT NULL,
 favorite INTEGER NOT NULL DEFAULT 0, rating TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
 position REAL NOT NULL DEFAULT 0,duration REAL NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS work_favorites(work TEXT PRIMARY KEY, favorite INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS media_works(id TEXT PRIMARY KEY, work TEXT NOT NULL);
 CREATE TEMP TABLE IF NOT EXISTS active(id TEXT PRIMARY KEY, work TEXT); DELETE FROM temp.active;
 CREATE TEMP TABLE IF NOT EXISTS upgraded_works(id TEXT PRIMARY KEY,legacy TEXT NOT NULL);
 DELETE FROM temp.upgraded_works;`)
	if err != nil {
		return err
	}
	for _, x := range items {
		work := workID(x.details)
		if work != "" && (len(x.details.Identifiers) > 0 || len(x.details.movieKeys) > 0) {
			if old := synopsisID(x.details); old != "" && old != work {
				if _, err = tx.Exec("INSERT INTO upgraded_works VALUES(?,?)", x.ID, old); err != nil {
					return err
				}
			}
		}
		if _, err = tx.Exec("INSERT INTO active VALUES(?,NULLIF(?,''))", x.ID, work); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO media(id,name,source) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,source=excluded.source", x.ID, x.Name, x.Source); err != nil {
			return err
		}
	}
	// Carry a previous shared favorite only when the same file still matches
	// its original synopsis group and that group resolves to one work.
	if _, err = tx.Exec(`WITH unambiguous AS (
 SELECT legacy FROM upgraded_works JOIN active USING(id)
 GROUP BY legacy HAVING COUNT(DISTINCT work)=1)
 INSERT OR IGNORE INTO work_favorites
 SELECT a.work,MAX(CASE WHEN COALESCE(h.work,'')='' THEN m.favorite
 WHEN h.work=u.legacy AND u.legacy IN (SELECT legacy FROM unambiguous) THEN COALESCE(w.favorite,0)
 ELSE 0 END)
 FROM active a JOIN media m ON m.id=a.id
 LEFT JOIN media_works h ON h.id=a.id
 LEFT JOIN upgraded_works u ON u.id=a.id
 LEFT JOIN work_favorites w ON w.work=h.work
 WHERE a.work IS NOT NULL GROUP BY a.work`); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO media_works SELECT id,coalesce(work,'') FROM active WHERE true
 ON CONFLICT(id) DO UPDATE SET work=excluded.work WHERE media_works.work!=excluded.work`); err != nil {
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
		m, e := requestStates(db, r)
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
		g, guest := guestFrom(r)
		if guest && v.Action != "clear" && !g.IDs[v.ID] {
			w.WriteHeader(404)
			return
		}
		update := func(fields string, args ...any) (sql.Result, error) {
			const scope = " WHERE id=? AND id IN (SELECT id FROM active)"
			if guest {
				return db.Exec("UPDATE guest_state SET "+fields+scope+" AND device=?", append(args, g.Device)...)
			}
			return db.Exec("UPDATE media SET "+fields+scope, args...)
		}
		switch v.Action {
		case "favorite":
			if guest {
				res, err = db.Exec(`UPDATE guest_state SET favorite=? WHERE device=? AND id IN (
    SELECT id FROM active WHERE id=? OR work=(SELECT work FROM active WHERE id=?))`, v.Favorite, g.Device, v.ID, v.ID)
				break
			}
			res, err = db.Exec("UPDATE work_favorites SET favorite=? WHERE work=(SELECT work FROM active WHERE id=?)", v.Favorite, v.ID)
			if err == nil {
				if n, _ := res.RowsAffected(); n == 0 {
					res, err = update("favorite=?", v.Favorite, v.ID)
				}
			}
		case "rating", "rating-only", "reason-only":
			if v.Rating != "" && v.Rating != "like" && v.Rating != "dislike" {
				w.WriteHeader(400)
				return
			}
			if v.Action == "rating-only" {
				res, err = update("rating=?", v.Rating, v.ID)
				break
			}
			switch v.Reason {
			case "", "cast", "story", "theme", "quality", "subtitles", "duplicate":
			default:
				w.WriteHeader(400)
				return
			}
			if v.Action == "reason-only" {
				res, err = update("reason=?", v.Reason, v.ID)
				break
			}
			res, err = update("rating=?,reason=?", v.Rating, v.Reason, v.ID)
		case "progress":
			if v.T < 0 || v.T > 604800 || (v.D != 0 && v.D < v.T) || v.D > 604800 {
				w.WriteHeader(400)
				return
			}
			res, err = update("position=?,duration=?,updated=?", v.T, v.D, time.Now().UnixMilli(), v.ID)
		case "clear":
			if guest {
				res, err = db.Exec("UPDATE guest_state SET position=0,duration=0,updated=0 WHERE device=?", g.Device)
				break
			}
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
