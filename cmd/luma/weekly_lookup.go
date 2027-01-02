package main

import (
	"context"
	"crypto/rand"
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

func weeklyVersions(next http.Handler, db *sql.DB, module string, check bool, scrape weeklyScrape, receivers ...*receiver) http.Handler {
	var x *receiver
	if len(receivers) > 0 {
		x = receivers[0]
	}
	offers := map[string]weeklyOffer{}
	var lock sync.Mutex
	var after time.Time
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enrich := r.URL.Path == "/api/v1/review/public-metadata"
		download := r.URL.Path == "/api/v1/review/weekly-download"
		if !download && !enrich && r.URL.Path != "/api/v1/review/public-versions" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		if download {
			if x == nil {
				w.WriteHeader(404)
				return
			}
			if !lock.TryLock() {
				w.WriteHeader(429)
				return
			}
			defer lock.Unlock()
			w.WriteHeader(x.confirmWeekly(r, db, offers))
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
		ctx := r.Context()
		var choices []weeklyOffer
		for key, o := range offers {
			if o.id == id || time.Now().After(o.until) {
				delete(offers, key)
			}
		}
		if x != nil && check {
			ctx = context.WithValue(ctx, offerKey{}, func(f delivery) {
				choices = append(choices, weeklyOffer{Token: rand.Text(), Name: f.filename, Bytes: f.Bytes, id: id, code: code, file: f, until: time.Now().Add(10 * time.Minute)})
			})
		}
		err := runBusModule(ctx, db, module, code, check, true)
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
		if x != nil {
			reason, err := weeklyBlock(tx, id, code)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			if reason != "" {
				choices = nil
			}
			for _, o := range choices {
				offers[o.Token] = o
			}
			json.NewEncoder(w).Encode(map[string]any{"hints": hints[code], "offers": choices, "blocked": reason})
			return
		}
		json.NewEncoder(w).Encode(hints[code])
	})
}

func weeklyBlock(tx *sql.Tx, id int64, code string) (string, error) {
	plans, err := candidatePlans(tx, "pending", id)
	if err != nil {
		return "", err
	}
	for _, p := range plans {
		if p.ID != id || p.Code != code {
			continue
		}
		if p.Reason != missingReference {
			return p.Reason, nil
		}
		var skip bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM candidate_interest WHERE candidate=? AND choice='skip')", id).Scan(&skip); err != nil {
			return "", err
		}
		if skip {
			return "已跳过，不提交下载", nil
		}
		return "", nil
	}
	return "候选状态已变化，请刷新", nil
}

// 只在本次进程保存核对过的来源，浏览器不能自选磁力地址或改写大小。
type offerKey struct{}
type weeklyOffer struct {
	Token string
	Name  string
	Bytes int64
	id    int64
	code  string
	file  delivery
	until time.Time
}

func (x *receiver) confirmWeekly(r *http.Request, db *sql.DB, offers map[string]weeklyOffer) int {
	var q struct {
		ID      int64
		Token   string
		Confirm bool
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 513))
	d.DisallowUnknownFields()
	if r.ContentLength > 512 || d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || !q.Confirm {
		return 400
	}
	o, ok := offers[q.Token]
	if !ok || o.id != q.ID || !time.Now().Before(o.until) {
		return 409
	}
	if !x.busy.CompareAndSwap(false, true) {
		return 429
	}
	defer x.busy.Store(false)
	delete(offers, q.Token)
	v := dispatchRequest{ID: q.ID, Confirm: true, dispatchPayload: o.file.dispatchPayload}
	return x.submitChecked(r.Context(), db, v, o.file, &o)
}

// 在同一事务内批准指定版本和预留额度，已有同编号、身份冲突等仍由计划检查。
func (o weeklyOffer) approve(tx *sql.Tx, v dispatchRequest) bool {
	if !v.Confirm || o.id != v.ID || o.file.dispatchPayload != v.dispatchPayload || !time.Now().Before(o.until) {
		return false
	}
	res, err := tx.Exec("UPDATE candidates SET status='approved' WHERE id=? AND code=? AND status='pending' AND EXISTS(SELECT 1 FROM temp.weekly_public WHERE code=? AND lookup AND checked>unixepoch()-86400) AND NOT EXISTS(SELECT 1 FROM candidate_interest WHERE candidate=? AND choice='skip')", o.id, o.code, o.code, o.id)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false
	}
	_, err = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'approve','approved',?)", o.id, time.Now().UnixMilli())
	return err == nil
}
