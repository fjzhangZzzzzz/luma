package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

type weeklyScore struct {
	Score  float64 `json:"score"`
	Votes  int     `json:"votes"`
	Enrich bool    `json:"enrich"`
	Lookup bool    `json:"lookup"`
}

// 仅本进程从公开榜单取得的编号有资格查询，历史评分和手动录入不授予出站权限。
func weeklySnapshot(tx *sql.Tx) (map[string]*weeklyScore, error) {
	var exists bool
	if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_temp_master WHERE type='table' AND name='weekly_public')").Scan(&exists); e != nil || !exists {
		return nil, e
	}
	rows, e := tx.Query("SELECT code,score,votes,lookup,enrich FROM temp.weekly_public WHERE checked>unixepoch()-86400")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := map[string]*weeklyScore{}
	for rows.Next() {
		var code string
		v := new(weeklyScore)
		if e = rows.Scan(&code, &v.Score, &v.Votes, &v.Lookup, &v.Enrich); e != nil {
			return nil, e
		}
		out[code] = v
	}
	return out, rows.Err()
}

type weeklyScrape func(context.Context, string) ([]byte, error)

func weeklyVersions(next http.Handler, db *sql.DB, module string, check bool, scrape weeklyScrape) http.Handler {
	var lock sync.Mutex
	var after time.Time
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enrich := r.URL.Path == "/api/v1/review/public-metadata"
		if !enrich && r.URL.Path != "/api/v1/review/public-versions" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var id int64
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
		if d.Decode(&id) != nil || id <= 0 || d.Decode(new(any)) != io.EOF {
			w.WriteHeader(400)
			return
		}
		var code string
		if (enrich && scrape == nil) || (!enrich && module == "") {
			w.WriteHeader(404)
			return
		}
		if db.QueryRowContext(r.Context(), "SELECT w.code FROM temp.weekly_public w JOIN candidates c USING(code) WHERE c.id=? AND c.status='pending' AND (CASE WHEN ? THEN w.enrich ELSE w.lookup END) AND w.checked>unixepoch()-86400", id, enrich).Scan(&code) != nil || !publicCode.MatchString(code) {
			w.WriteHeader(404)
			return
		}
		if !lock.TryLock() {
			w.WriteHeader(429)
			return
		}
		defer lock.Unlock()
		if time.Now().Before(after) {
			w.WriteHeader(429)
			return
		}
		defer func() { after = time.Now().Add(5 * time.Second) }()
		if enrich {
			raw, err := scrape(r.Context(), code)
			if err != nil {
				w.WriteHeader(502)
				return
			}
			features, err := parseCandidateNFO(raw)
			if err != nil || len(features.Actors)+len(features.Genres)+len(features.Plot)+len(features.Ratings) == 0 {
				w.WriteHeader(422)
				return
			}
			tx, err := db.BeginTx(r.Context(), nil)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			defer tx.Rollback()
			// 外部请求期间可能已完成审核或切换榜单。
			var one int
			if tx.QueryRow("SELECT 1 FROM candidates c JOIN temp.weekly_public w USING(code) WHERE c.id=? AND c.code=? AND c.status='pending' AND w.enrich AND w.checked>unixepoch()-86400", id, code).Scan(&one) != nil {
				w.WriteHeader(409)
				return
			}
			if saveSourcedFeatures(tx, code, features, "Javinizer") != nil || tx.Commit() != nil {
				w.WriteHeader(500)
				return
			}
			w.WriteHeader(204)
			return
		}
		err := runBusModule(r.Context(), db, module, code, check, true)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		tx, e := db.BeginTx(r.Context(), nil)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		hints, e := readHints(tx)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(hints[code])
	})
}
