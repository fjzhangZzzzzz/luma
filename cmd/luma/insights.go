package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync"
)

type insightSummary struct {
	Enabled    bool `json:"enabled"`
	Shown      int  `json:"shown"`
	Rated      int  `json:"rated"`
	Liked      int  `json:"liked"`
	Disliked   int  `json:"disliked"`
	Repeated   int  `json:"repeated"`
	Discovered int  `json:"discovered"`
	Technical  int  `json:"technical"`
}

// No title, raw feedback, timestamp, request identifier or viewing history is
// copied into analytics. Corrected ratings are read directly from active media.
func readInsights(db *sql.DB) (insightSummary, error) {
	var s insightSummary
	e := db.QueryRow(`WITH works AS (
 SELECT coalesce('w:'||active.work,'f:'||media.id) AS k,
 max(position>0 OR duration>0) AS played,
 max(rating='like') AS liked, max(rating='dislike') AS disliked,
 max(rating<>'' AND reason IN ('quality','subtitles','duplicate')) AS technical
 FROM media JOIN active USING(id) GROUP BY k
 )
 SELECT (SELECT enabled FROM insight_settings WHERE id=1), count(*),
 count(*) FILTER (WHERE liked OR disliked),
 count(*) FILTER (WHERE liked AND NOT disliked),
 count(*) FILTER (WHERE disliked AND NOT liked),
 count(*) FILTER (WHERE views>=2 AND disliked AND NOT liked),
 count(*) FILTER (WHERE NOT prior AND (played OR liked OR disliked)),
 count(*) FILTER (WHERE technical)
 FROM insight_shows LEFT JOIN works USING(k)`).Scan(&s.Enabled, &s.Shown, &s.Rated, &s.Liked, &s.Disliked, &s.Repeated, &s.Discovered, &s.Technical)
	return s, e
}

func registerInsights(mux *http.ServeMux, db *sql.DB, items []item) error {
	if e := initQueue(db); e != nil {
		return e
	}
	_, e := db.Exec(`CREATE TABLE IF NOT EXISTS insight_settings(id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL);
 INSERT OR IGNORE INTO insight_settings VALUES(1,0);
 CREATE TABLE IF NOT EXISTS insight_shows(k TEXT PRIMARY KEY,views INTEGER NOT NULL,prior INTEGER NOT NULL)`)
	if e != nil {
		return e
	}
	rank := sync.OnceValue(func() func(map[string]state) []recommendation { return groupRanking(items) })
	mux.HandleFunc("/api/v1/insights", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		_, guest := guestFrom(r)
		origins := r.Header.Values("Origin")
		if guest || r.TLS != nil || err != nil || !net.ParseIP(ip).IsLoopback() || r.Host != "127.0.0.1:18096" || r.URL.RawQuery != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" || len(origins) > 1 || (len(origins) == 1 && origins[0] != "http://127.0.0.1:18096") {
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case "GET":
			s, e := readInsights(db)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(s)
		case "POST":
			if len(origins) != 1 || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(403)
				return
			}
			var action string
			var ids []string
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			if !advisorObject(d, map[string]any{"action": &action, "ids": &ids}) || d.Decode(new(any)) != io.EOF || (ids != nil && action != "show") {
				w.WriteHeader(400)
				return
			}
			switch action {
			case "enable", "disable", "reset":
				tx, e := db.Begin()
				if e != nil {
					w.WriteHeader(500)
					return
				}
				defer tx.Rollback()
				if action == "reset" {
					_, e = tx.Exec("DELETE FROM insight_shows")
				}
				if e == nil {
					_, e = tx.Exec("UPDATE insight_settings SET enabled=? WHERE id=1", action == "enable")
				}
				if e != nil || tx.Commit() != nil {
					w.WriteHeader(500)
					return
				}
				w.WriteHeader(204)
			case "show":
				if len(ids) < 1 || len(ids) > 12 {
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(recordInsights(db, items, ids, rank()))
			default:
				w.WriteHeader(400)
			}
		default:
			w.WriteHeader(405)
		}
	})
	return nil
}

func recordInsights(db *sql.DB, items []item, ids []string, rank func(map[string]state) []recommendation) int {
	var enabled bool
	var revision int64
	if db.QueryRow("SELECT enabled,total_changes() FROM insight_settings WHERE id=1").Scan(&enabled, &revision) != nil {
		return 500
	}
	if !enabled {
		return 409
	}
	states, e := readStates(db)
	if e != nil {
		return 500
	}
	hidden, e := recommendationExclusions(db, items)
	if e != nil {
		return 500
	}
	for id := range hidden {
		delete(states, id)
	}
	offered := map[string]bool{}
	for _, v := range rank(states) {
		offered[v.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			return 400
		}
		if !offered[id] {
			return 409
		}
		seen[id] = true
	}
	tx, e := db.Begin()
	if e != nil {
		return 500
	}
	defer tx.Rollback()
	// openStore uses one SQLite connection. Refuse a stale batch if feedback,
	// consent or the active index changed during the ranking calculation.
	var unchanged bool
	if tx.QueryRow("SELECT enabled AND total_changes()=? FROM insight_settings WHERE id=1", revision).Scan(&unchanged) != nil {
		return 500
	}
	if !unchanged {
		return 409
	}
	for _, id := range ids {
		result, e := tx.Exec(`INSERT INTO insight_shows(k,views,prior)
 SELECT coalesce('w:'||a.work,'f:'||a.id),1,EXISTS(
 SELECT 1 FROM active b JOIN media m ON m.id=b.id WHERE
 (b.id=a.id OR b.work=a.work) AND (m.position>0 OR m.duration>0))
 FROM active a WHERE a.id=?
 ON CONFLICT(k) DO UPDATE SET views=views+1`, id)
		if e != nil {
			return 500
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return 409
		}
	}
	if tx.Commit() != nil {
		return 500
	}
	return 204
}
