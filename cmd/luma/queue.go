package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type queueInput struct {
	Code      string `json:"code"`
	Title     string `json:"title"`
	Height    int    `json:"height"`
	Classic   bool   `json:"classic"`
	Qualified bool   `json:"qualified"`
	Story     bool   `json:"story"`
	Subtitles bool   `json:"subtitles"`
}
type queueItem struct {
	queueInput
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Suggestion string `json:"suggestion"`
	Reason     string `json:"reason"`
}
type queueEvent struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
	Status string `json:"status"`
	At     int64  `json:"at"`
}

func (q *queueItem) assess() {
	switch {
	case q.Height == 0:
		q.Suggestion, q.Reason = "review", "缺少画质信息，待核实"
	case q.Height < 720:
		q.Suggestion, q.Reason = "archive", "低于 720p"
	case q.Height < 1080 && !q.Classic && !q.Qualified:
		q.Suggestion, q.Reason = "archive", "低于 1080p，未标记经典或评分达标"
	case q.Height < 1080:
		q.Suggestion, q.Reason = "approve", "经典或评分达标，允许 720p"
	case q.Height >= 1440:
		q.Suggestion, q.Reason = "approve", "达到高清优选画质"
	default:
		q.Suggestion, q.Reason = "approve", "达到 1080p"
	}
	if q.Story {
		q.Reason += "。剧情片优先中文字幕"
	} else {
		q.Reason += "。同作优先画质"
	}
	if q.Subtitles {
		q.Reason += "，已有中文字幕"
	} else {
		q.Reason += "，缺少中文字幕不影响入库"
	}
}

var queueCode = regexp.MustCompile(`^[A-Z0-9]+([ _-]+[A-Z0-9]+)*$`)
var queueSeparator = regexp.MustCompile(`[ _-]+`)

func initQueue(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS candidates(
 id INTEGER PRIMARY KEY,code TEXT NOT NULL UNIQUE,title TEXT NOT NULL,height INTEGER NOT NULL,
 classic INTEGER NOT NULL, qualified INTEGER NOT NULL, story INTEGER NOT NULL, subtitles INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','archived')));
 CREATE TABLE IF NOT EXISTS review_actors(
 id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL,actors TEXT NOT NULL);
 INSERT OR IGNORE INTO review_actors VALUES(1,0,'[]');
 CREATE TABLE IF NOT EXISTS candidate_features(
 candidate INTEGER PRIMARY KEY REFERENCES candidates(id),features TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS import_evidence(
 media_id TEXT PRIMARY KEY,candidate INTEGER NOT NULL UNIQUE REFERENCES candidates(id),
 bytes INTEGER NOT NULL,modified INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS rating_matches(
 candidate INTEGER PRIMARY KEY REFERENCES candidates(id),reason TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS candidate_events(
 seq INTEGER PRIMARY KEY, candidate INTEGER NOT NULL REFERENCES candidates(id),
 action TEXT NOT NULL,status TEXT NOT NULL,at INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS preview_decisions(
 candidate INTEGER NOT NULL REFERENCES candidates(id),media_id TEXT NOT NULL,
 decision TEXT NOT NULL CHECK(decision IN ('keep','archive','upgrade')),
 version INTEGER NOT NULL CHECK(version>0),PRIMARY KEY(candidate,media_id));
 CREATE TABLE IF NOT EXISTS preview_limits(
 id INTEGER PRIMARY KEY CHECK(id=1),tasks INTEGER NOT NULL,bytes INTEGER NOT NULL,
 parallel INTEGER NOT NULL,version INTEGER NOT NULL);
 INSERT OR IGNORE INTO preview_limits VALUES(1,0,0,0,0);
 CREATE TABLE IF NOT EXISTS candidate_interest(
 candidate INTEGER PRIMARY KEY REFERENCES candidates(id),
 choice TEXT NOT NULL CHECK(choice IN ('want','skip','')),version INTEGER NOT NULL CHECK(version>0));
 CREATE TABLE IF NOT EXISTS preview_window(candidate INTEGER PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS candidate_interest_scope(
 candidate INTEGER PRIMARY KEY REFERENCES candidate_interest(candidate) ON DELETE CASCADE,
 version INTEGER NOT NULL, scope TEXT NOT NULL CHECK(scope IN ('cast','genre','item')));
 CREATE TABLE IF NOT EXISTS preview_taste(
 candidate INTEGER PRIMARY KEY REFERENCES candidates(id), rating TEXT NOT NULL,
 reason TEXT NOT NULL, version INTEGER NOT NULL CHECK(version>0));
 CREATE TABLE IF NOT EXISTS dispatch_outbox(
 candidate INTEGER PRIMARY KEY REFERENCES candidates(id),source_id TEXT NOT NULL UNIQUE,
 target TEXT NOT NULL UNIQUE,request_id TEXT NOT NULL UNIQUE,status TEXT NOT NULL CHECK(status IN ('unknown','accepted')),at INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS offline_receipts(
 candidate INTEGER PRIMARY KEY REFERENCES dispatch_outbox(candidate),
 scope TEXT NOT NULL,task_id TEXT NOT NULL,filename TEXT NOT NULL,
 UNIQUE(scope,task_id),UNIQUE(scope,filename));
 CREATE TABLE IF NOT EXISTS offline_packages(
 candidate INTEGER PRIMARY KEY REFERENCES offline_receipts(candidate) ON DELETE CASCADE,
 folder TEXT NOT NULL,video_bytes INTEGER NOT NULL CHECK(video_bytes>0));
 CREATE TABLE IF NOT EXISTS offline_digests(candidate INTEGER PRIMARY KEY REFERENCES offline_receipts(candidate), sha256 TEXT NOT NULL CHECK(length(sha256)=64));
 CREATE TABLE IF NOT EXISTS offline_sizes(
 candidate INTEGER PRIMARY KEY REFERENCES offline_receipts(candidate) ON DELETE CASCADE,
 expected INTEGER NOT NULL CHECK(expected>0));
 CREATE VIEW IF NOT EXISTS staged_targets AS
 SELECT d.candidate,coalesce(o.filename,d.target) AS filename,coalesce(o.scope,'') AS scope
 FROM dispatch_outbox d LEFT JOIN offline_receipts o USING(candidate);`)
	return err
}

func registerQueue(mux *http.ServeMux, db *sql.DB) error {
	if err := initQueue(db); err != nil {
		return err
	}
	mux.HandleFunc("GET /api/v1/queue", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		audit := r.URL.Query().Get("audit") == "1"
		query := "SELECT id,code,title,height,classic,qualified,story,subtitles,status,coalesce((SELECT reason FROM rating_matches WHERE candidate=candidates.id),'') FROM candidates ORDER BY id DESC"
		if audit {
			query = "SELECT candidate,action,status,at FROM candidate_events ORDER BY seq DESC"
		}
		rows, e := db.QueryContext(r.Context(), query)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		defer rows.Close()
		result := []any{}
		for rows.Next() {
			if audit {
				var ev queueEvent
				e = rows.Scan(&ev.ID, &ev.Action, &ev.Status, &ev.At)
				result = append(result, ev)
			} else {
				var q queueItem
				var matched string
				e = rows.Scan(&q.ID, &q.Code, &q.Title, &q.Height, &q.Classic, &q.Qualified, &q.Story, &q.Subtitles, &q.Status, &matched)
				q.assess()
				if matched != "" {
					q.Reason += "。" + matched
				}
				result = append(result, q)
			}
			if e != nil {
				w.WriteHeader(500)
				return
			}
		}
		if rows.Err() != nil {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(result)
	})
	mux.HandleFunc("POST /api/v1/queue", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != "http://127.0.0.1:18096" {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(changeQueue(db, r, w))
	})
	return nil
}

func changeQueue(db *sql.DB, r *http.Request, w http.ResponseWriter) int {
	var v struct {
		queueInput
		candidateFeatures
		Action string
		ID     int64
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF {
		return 400
	}
	tx, e := db.BeginTx(r.Context(), nil)
	if e != nil {
		return 500
	}
	defer tx.Rollback()
	status := "pending"
	switch v.Action {
	case "add":
		if v.ID != 0 || !v.candidateFeatures.valid() {
			return 400
		}
		v.ID, e = insertCandidate(tx, v.queueInput)
		if e == errCandidate {
			return 400
		}
		if e == sql.ErrNoRows {
			return 409
		}
		if e != nil {
			return 500
		}
		if saveCandidateFeatures(tx, v.Code, v.candidateFeatures) != nil {
			return 500
		}
	case "approve", "archive", "undo":
		if v.ID <= 0 || v.queueInput != (queueInput{}) || v.Actors != nil || v.Genres != nil || v.Ratings != nil || v.Plot != "" {
			return 400
		}
		var old string
		var dispatched bool
		e = tx.QueryRow("SELECT status,EXISTS(SELECT 1 FROM dispatch_outbox WHERE candidate=candidates.id) FROM candidates WHERE id=?", v.ID).Scan(&old, &dispatched)
		if e == sql.ErrNoRows {
			return 404
		}
		if e != nil {
			return 500
		}
		// 即使结果未知，派发也可能已经生效。
		if dispatched || (old == "pending") == (v.Action == "undo") {
			return 409
		}
		if v.Action == "approve" {
			status = "approved"
		} else if v.Action == "archive" {
			status = "archived"
		}
		if _, e = tx.Exec("UPDATE candidates SET status=? WHERE id=?", status, v.ID); e != nil {
			return 500
		}
	default:
		return 400
	}
	if _, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,?,?,?)", v.ID, v.Action, status, time.Now().UnixMilli()); e != nil {
		return 500
	}
	if tx.Commit() != nil {
		return 500
	}
	return 204
}

var errCandidate = errors.New("invalid candidate")

func insertCandidate(tx *sql.Tx, v queueInput) (int64, error) {
	var id int64
	v.Code = strings.ToUpper(strings.TrimSpace(v.Code))
	v.Title = strings.TrimSpace(v.Title)
	if len(v.Code) > 64 || !queueCode.MatchString(v.Code) || len(v.Title) > 512 || strings.IndexFunc(v.Title, unicode.IsControl) >= 0 || v.Height < 0 || v.Height > 8640 {
		return 0, errCandidate
	}
	v.Code = queueSeparator.ReplaceAllString(v.Code, "-")
	e := tx.QueryRow(`INSERT INTO candidates(code,title,height,classic,qualified,story,subtitles)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(code) DO NOTHING RETURNING id`, v.Code, v.Title, v.Height, v.Classic, v.Qualified, v.Story, v.Subtitles).Scan(&id)

	return id, e
}
