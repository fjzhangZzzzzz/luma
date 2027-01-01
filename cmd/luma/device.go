package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxDevices = 8

// Keep existing credentials valid across the single-device schema upgrade.
// AUTOINCREMENT prevents stale browser tabs from revoking a newly paired device.
func loadPairing(db *sql.DB) (*pairing, error) {
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS linked_devices(
 id INTEGER PRIMARY KEY AUTOINCREMENT,digest BLOB UNIQUE NOT NULL CHECK(length(digest)=32),
 expires INTEGER NOT NULL)`); e != nil {
		return nil, e
	}
	var legacy bool
	if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='paired_device')").Scan(&legacy); e != nil {
		return nil, e
	}
	if legacy {
		if _, e = tx.Exec("INSERT INTO linked_devices(id,digest,expires) SELECT id,digest,expires FROM paired_device; DROP TABLE paired_device"); e != nil {
			return nil, e
		}
	}
	if _, e = tx.Exec("DELETE FROM linked_devices WHERE expires<=?", time.Now().Unix()); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	return &pairing{db: db, pending: make(map[string]pendingLink)}, nil
}

type pendingLink struct {
	digest  [32]byte
	expires time.Time
}
type pairing struct {
	sync.Mutex
	db       *sql.DB
	pending  map[string]pendingLink
	attempts int
}

func (p *pairing) prune() {
	for code, v := range p.pending {
		if !time.Now().Before(v.expires) {
			delete(p.pending, code)
		}
	}
	if len(p.pending) == 0 {
		p.attempts = 0
	}
}

func (p *pairing) list(w http.ResponseWriter) {
	rows, e := p.db.Query("SELECT id,expires FROM linked_devices WHERE expires>? ORDER BY id", time.Now().Unix())
	if e != nil {
		w.WriteHeader(500)
		return
	}
	defer rows.Close()
	type linked struct {
		ID      int64 `json:"id"`
		Expires int64 `json:"expires"`
	}
	result := []linked{}
	for rows.Next() {
		var v linked
		if rows.Scan(&v.ID, &v.Expires) != nil {
			w.WriteHeader(500)
			return
		}
		v.Expires *= 1000
		result = append(result, v)
	}
	if rows.Err() != nil {
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (p *pairing) web(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		origin := r.Header.Get("Origin")
		if r.Host != "127.0.0.1:18096" || r.Header.Get("Sec-Fetch-Site") == "cross-site" || origin != "" && origin != "http://127.0.0.1:18096" {
			w.WriteHeader(403)
			return
		}
		if r.Method == "GET" {
			p.list(w)
			return
		}
		code := r.Header.Get("X-Luma-Device")
		if r.Method != "POST" || origin == "" || code == "" {
			w.WriteHeader(403)
			return
		}
		p.Lock()
		defer p.Unlock()
		if code == "disconnect" {
			if _, e := p.db.Exec("DELETE FROM linked_devices"); e != nil {
				w.WriteHeader(500)
				return
			}
			clear(p.pending)
			w.WriteHeader(204)
			return
		}
		if key, ok := strings.CutPrefix(code, "disconnect:"); ok {
			id, e := strconv.ParseInt(key, 10, 64)
			if e != nil || id <= 0 {
				w.WriteHeader(400)
				return
			}
			res, e := p.db.Exec("DELETE FROM linked_devices WHERE id=?", id)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				w.WriteHeader(404)
				return
			}
			w.WriteHeader(204)
			return
		}
		p.prune()
		pending, ok := p.pending[code]
		if !ok || p.attempts >= 5 {
			p.attempts++
			w.WriteHeader(403)
			return
		}
		tx, e := p.db.Begin()
		if e != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		now := time.Now()
		if _, e = tx.Exec("DELETE FROM linked_devices WHERE expires<=?", now.Unix()); e != nil {
			w.WriteHeader(500)
			return
		}
		res, e := tx.Exec("INSERT INTO linked_devices(digest,expires) SELECT ?,? WHERE (SELECT count(*) FROM linked_devices)<?", pending.digest[:], now.Add(30*24*time.Hour).Unix(), maxDevices)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			w.WriteHeader(409)
			return
		}
		if tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		delete(p.pending, code)
		w.WriteHeader(204)
	})
}

func (p *pairing) start(w http.ResponseWriter) {
	p.Lock()
	defer p.Unlock()
	p.prune()
	if len(p.pending) >= maxDevices || p.attempts >= 5 {
		w.WriteHeader(429)
		return
	}
	for {
		n, e := rand.Int(rand.Reader, big.NewInt(1000000))
		if e != nil {
			w.WriteHeader(500)
			return
		}
		code := fmt.Sprintf("%06d", n.Int64())
		if _, used := p.pending[code]; used {
			continue
		}
		token := rand.Text()
		p.pending[code] = pendingLink{sha256.Sum256([]byte(token)), time.Now().Add(2 * time.Minute)}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"code":%q,"token":%q}`, code, token)
		return
	}
}

func (p *pairing) device(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != "127.0.0.1:18097" || r.Header.Get("Origin") != "" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/api/v1/pair" && r.Method == "POST" && r.Header.Get("X-Luma-Pair") == "start" {
			p.start(w)
			return
		}
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer || token == "" {
			w.WriteHeader(401)
			return
		}
		digest := sha256.Sum256([]byte(token))
		var ok bool
		if p.db.QueryRow("SELECT EXISTS(SELECT 1 FROM linked_devices WHERE digest=? AND expires>?)", digest[:], time.Now().Unix()).Scan(&ok) != nil {
			w.WriteHeader(500)
			return
		}
		if !ok {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/v1/linked" {
			w.WriteHeader(204)
			return
		}
		endpoint := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		group, _, _ := strings.Cut(endpoint, "/")
		allowed := endpoint == "library" || endpoint == "state" || group == "media" || group == "poster" || group == "backdrop" || (endpoint == "recommendations" && r.Method == "GET")
		if path.Clean(r.URL.Path) != r.URL.Path || r.URL.RawPath != "" || !allowed {
			w.WriteHeader(403)
			return
		}
		r.Host = "127.0.0.1:18096"
		r.Header.Del("Authorization")
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		next.ServeHTTP(w, r)
	})
}
