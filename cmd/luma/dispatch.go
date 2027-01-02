package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"time"
)

type dispatchPayload struct {
	SourceID string `json:"sourceId"`
	Target   string `json:"target"`
}
type dispatchRequest struct {
	Revision string `json:"revision,omitempty"`
	dispatchPayload
	ID      int64 `json:"id"`
	Confirm bool  `json:"confirm"`
}

var dispatchTokenPattern = regexp.MustCompile(`^[A-Z2-7]{26,128}$`)

func localAdminRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback() && r.Host == "127.0.0.1:18096" && len(r.Header.Values("Sec-Fetch-Site")) <= 1 && r.Header.Get("Sec-Fetch-Site") != "cross-site"
}
func localJSONPost(r *http.Request) bool {
	return r.Method == "POST" && localAdminRequest(r) && len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == "http://127.0.0.1:18096" && len(r.Header.Values("Content-Type")) == 1 && r.Header.Get("Content-Type") == "application/json" && r.URL.RawQuery == "" && !r.URL.ForceQuery
}

func persistentDispatchDB(db *sql.DB) bool {
	var file string
	return db != nil && db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file) == nil && file != ""
}

func registerDispatch(mux *http.ServeMux, db *sql.DB, endpoint, key string) error {
	enabled := endpoint != "" || key != ""
	if enabled {
		if db == nil || !validDiscoveryURL(endpoint) || len(key) > 4096 || !regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`).MatchString(key) {
			return errors.New("invalid dispatch configuration")
		}
		// SQLite 对临时数据库和内存数据库都返回空的主数据库文件名，
		// 即使用 URI 指定也一样。两者都无法持久保存防重放记录。
		if !persistentDispatchDB(db) {
			return errors.New("dispatch requires a persistent database")
		}
	}
	if db == nil {
		return nil
	}
	if e := initQueue(db); e != nil {
		return e
	}
	registerPreviewDecisions(mux, db)
	registerDispatchHistory(mux, db, enabled, nil)
	if !enabled {
		return nil
	}
	mux.HandleFunc("POST /api/v1/dispatch/reconcile", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var v dispatchRequest
		var receipt string
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		fields := map[string]any{"id": &v.ID, "sourceId": &v.SourceID, "target": &v.Target, "receipt": &receipt, "confirm": &v.Confirm}
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || !v.Confirm || v.ID < 1 || !sourceIDPattern.MatchString(v.SourceID) || v.Target == "" || !dispatchTokenPattern.MatchString(receipt) {
			w.WriteHeader(400)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		now := time.Now()
		// 为出站请求留足整个超时时间后才允许操作员确认。
		result, err := tx.Exec(`UPDATE dispatch_outbox SET status='accepted',at=?
 WHERE candidate=? AND source_id=? AND target=? AND request_id=? AND status='unknown' AND at<=?
 AND EXISTS(SELECT 1 FROM candidates WHERE id=? AND status='approved')`, now.UnixMilli(), v.ID, v.SourceID, v.Target, receipt, now.Add(-30*time.Second).UnixMilli(), v.ID)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			w.WriteHeader(409)
			return
		}
		result, err = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'dispatch-reconciled','approved',?)", v.ID, now.UnixMilli())
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 || tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/v1/dispatch", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if len(r.Header.Values("X-Luma-Expected-SHA256")) != 0 {
			w.WriteHeader(409)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://127.0.0.1:18096" {
			w.WriteHeader(403)
			return
		}
		var v dispatchRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))

		if !v.decode(d) || !v.Confirm || v.ID < 1 || !sourceIDPattern.MatchString(v.SourceID) || v.Target == "" {
			w.WriteHeader(400)
			return
		}
		body, _ := json.Marshal(v.dispatchPayload)
		req, e := http.NewRequestWithContext(r.Context(), "POST", endpoint, bytes.NewReader(body))
		if e != nil {
			w.WriteHeader(500)
			return
		}
		requestID := rand.Text()
		if status := reserveDispatch(db, v, requestID); status != 0 {
			w.WriteHeader(status)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Idempotency-Key", requestID)
		// 使用新连接，禁用代理、重定向和 POST 自动重放。
		req.GetBody = nil
		c := &http.Client{Timeout: 10 * time.Second,
			Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := c.Do(req)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 || !acceptDispatch(db, v.ID) {
			w.WriteHeader(502)
			return
		}
		w.WriteHeader(204)
	})
	return nil
}

func (v dispatchRequest) matches(p planEntry) bool {
	return p.ID == v.ID && p.Revision == v.Revision && !p.Blocked && p.SourceID == v.SourceID && p.Target == v.Target
}

// 重新验证已批准的计划，持久记录结果未知的状态后才发出唯一一次外部请求。
// 进程重启也不得重放该条目。
func reserveDispatch(db *sql.DB, v dispatchRequest, requestID string) int {
	return reserveWithBudget(db, v, requestID, offlineBudget{}, 0)
}
func reserveWithBudget(db *sql.DB, v dispatchRequest, requestID string, budget offlineBudget, size int64) int {
	return reserveChecked(db, v, requestID, budget, size, nil)
}
func reserveChecked(db *sql.DB, v dispatchRequest, requestID string, budget offlineBudget, size int64, offer *weeklyOffer) int {
	tx, e := db.Begin()
	if e != nil {
		return 500
	}
	defer tx.Rollback()
	if offer != nil && !offer.approve(tx, v) {
		return 409
	}
	plan, e := readPlanTx(tx)
	if e != nil {
		return 500
	}
	for _, p := range plan {
		if offer != nil && p.ID == v.ID && p.Code == offer.code && p.Blocked && p.Reason == missingReference {
			p.Blocked = false
			p.SourceID = v.SourceID
			p.Target = v.Target
		}
		if !v.matches(p) {
			continue
		}
		at := time.Now()
		now := at.UnixMilli()
		res, e := tx.Exec("INSERT INTO dispatch_outbox(candidate,source_id,target,request_id,status,at) VALUES(?,?,?,?,'unknown',?) ON CONFLICT DO NOTHING", p.ID, p.SourceID, p.Target, requestID, now)
		if e != nil {
			return 500
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return 409
		}
		if code := budget.check(tx, p.ID, size, at); code != 0 {
			return code
		}
		if _, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'dispatch-unknown','approved',?)", p.ID, now); e != nil || tx.Commit() != nil {
			return 500
		}
		return 0
	}
	return 409
}

func acceptDispatch(db *sql.DB, id int64) bool { return acceptWithReceipt(db, id, "", "", "") }
func acceptWithReceipt(db *sql.DB, id int64, scope, taskID, filename string) bool {
	return acceptDelivery(db, id, scope, taskID, filename, 0)
}
func acceptDelivery(db *sql.DB, id int64, scope, taskID, filename string, expected int64) bool {
	return acceptCheckedDelivery(db, id, scope, taskID, filename, expected, "", "", 0)
}
func acceptCheckedDelivery(db *sql.DB, id int64, scope, taskID, filename string, expected int64, digest, folder string, videoBytes int64) bool {
	if digest != "" && (scope == "" || expected <= 0 || !deliveryHash.MatchString(digest)) {
		return false
	}
	tx, e := db.Begin()
	if e != nil {
		return false
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	res, e := tx.Exec("UPDATE dispatch_outbox SET status='accepted',at=? WHERE candidate=? AND status='unknown'", now, id)
	if e != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false
	}
	if scope != "" {
		if _, e = tx.Exec("INSERT INTO offline_receipts(candidate,scope,task_id,filename) VALUES(?,?,?,?)", id, scope, taskID, filename); e != nil {
			return false
		}
		if folder != "" {
			if !validPackageFolder(folder) || videoBytes <= 0 || videoBytes > expected {
				return false
			}
			if _, e = tx.Exec("INSERT INTO offline_packages(candidate,folder,video_bytes) VALUES(?,?,?)", id, folder, videoBytes); e != nil {
				return false
			}
		}
		if digest != "" {
			if _, e = tx.Exec("INSERT INTO offline_digests(candidate,sha256) VALUES(?,?)", id, digest); e != nil {
				return false
			}
		}
		if expected > 0 {
			if _, e = tx.Exec("INSERT INTO offline_sizes(candidate,expected) VALUES(?,?)", id, expected); e != nil {
				return false
			}
		}
	}
	_, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) SELECT id,'dispatch-accepted',status,? FROM candidates WHERE id=?", now, id)
	return e == nil && tx.Commit() == nil
}

// 不可逆操作的确认必须明确无歧义，重复键也要拒绝。
func (v *dispatchRequest) decode(d *json.Decoder) bool {
	fields := map[string]any{"id": &v.ID, "sourceId": &v.SourceID, "target": &v.Target, "confirm": &v.Confirm}
	fields["revision"] = &v.Revision
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, e = d.Token()
		key, ok := tok.(string)
		if e != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	if _, absent := fields["revision"]; !absent && !dispatchTokenPattern.MatchString(v.Revision) {
		return false
	}
	delete(fields, "revision")
	tok, e = d.Token()
	return e == nil && tok == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}

func registerDispatchHistory(mux *http.ServeMux, db *sql.DB, enabled bool, source *previewSource) {
	if source != nil {
		registerStaging(mux, db, source)
	}
	mux.HandleFunc("GET /api/v1/dispatch", func(w http.ResponseWriter, r *http.Request) {
		if source != nil && !localAdminRequest(r) {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		rows, e := db.QueryContext(r.Context(), "SELECT candidate,source_id,target,status,at,filename,scope, CASE WHEN request_id LIKE 'openlist115:%' THEN 'openlist115' WHEN request_id LIKE 'verified:%' THEN 'verified' ELSE '' END, EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=dispatch_outbox.candidate AND e.action='dispatch-reconciled'), EXISTS(SELECT 1 FROM candidates c WHERE c.id=dispatch_outbox.candidate AND c.status='approved'), EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=dispatch_outbox.candidate AND e.action='staged-import') FROM dispatch_outbox JOIN staged_targets USING(candidate) ORDER BY at DESC")
		if e != nil {
			w.WriteHeader(500)
			return
		}
		defer rows.Close()
		type record struct {
			approved        bool
			filename, scope string
			Receiver        string `json:"receiver,omitempty"`
			Imported        bool   `json:"imported,omitempty"`
			acquisitionMatch
			previewDecision
			Taste        *previewTaste `json:"taste,omitempty"`
			SizeMismatch bool          `json:"sizeMismatch,omitempty"`
			Staged       *stagedMedia  `json:"staged,omitempty"`
			CanReconcile bool          `json:"canReconcile,omitempty"`
			Reconciled   bool          `json:"reconciled,omitempty"`
			dispatchPayload
			ID     int64  `json:"id"`
			Status string `json:"status"`
			At     int64  `json:"at"`
		}
		result := []record{}
		for rows.Next() {
			var v record
			if e = rows.Scan(&v.ID, &v.SourceID, &v.Target, &v.Status, &v.At, &v.filename, &v.scope, &v.Receiver, &v.Reconciled, &v.approved, &v.Imported); e != nil {
				w.WriteHeader(500)
				return
			}
			v.CanReconcile = v.Receiver == "" && enabled && v.Status == "unknown" && localAdminRequest(r)
			result = append(result, v)
		}
		if rows.Err() != nil {
			w.WriteHeader(500)
			return
		}
		if privateReview(r) {
			rows, err := db.QueryContext(r.Context(), `SELECT DISTINCT p.candidate,coalesce(t.rating,''),coalesce(t.reason,''),coalesce(t.version,0)
 FROM preview_decisions p LEFT JOIN preview_taste t ON t.candidate=p.candidate`)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			byID := map[int64]*previewTaste{}
			for rows.Next() {
				var id int64
				var taste previewTaste
				if rows.Scan(&id, &taste.Rating, &taste.Reason, &taste.Version) != nil {
					rows.Close()
					w.WriteHeader(500)
					return
				}
				byID[id] = &taste
			}
			rows.Close()
			if rows.Err() != nil {
				w.WriteHeader(500)
				return
			}
			for i := range result {
				if result[i].approved {
					result[i].Taste = byID[result[i].ID]
				}
			}
		}
		matches, err := acquisitionIndex(db)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		var decisions map[previewKey]previewDecision
		if localAdminRequest(r) {
			decisions, err = readDecisions(db)
			if err != nil {
				w.WriteHeader(500)
				return
			}
		}
		var files map[string]item
		mismatches := map[string]bool{}
		var loaded bool
		for i, v := range result {
			if v.Status == "accepted" {
				if source != nil && decisions != nil && v.approved && !v.Imported && (v.scope == "" || v.scope == source.scope()) {
					if !loaded {
						loaded = true
						files, err = source.checkedSnapshot(r.Context(), db, 0, mismatches)
						if err != nil {
							w.Header().Set("X-Luma-Staging-Unavailable", "1")
						}
					}
					result[i].SizeMismatch = mismatches[v.filename]
					if id, ok := source.identity(files, v.filename); ok {
						d := decisions[previewKey{v.ID, id}]
						d.CanDecide = true
						result[i].Staged = &stagedMedia{id, d}
					}
				}
				match := matches[v.Target]
				result[i].acquisitionMatch = match
				if decisions != nil && match.MediaID != "" {
					result[i].previewDecision = decisions[previewKey{v.ID, match.MediaID}]
					result[i].CanDecide = true
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
}
