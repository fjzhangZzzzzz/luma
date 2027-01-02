package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxDevices = 8

var selectedMediaID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// A selected token never authenticates as an owner if its scope is missing.
// Existing owner digests retain their original representation.
func selectedDigest(digest [32]byte) [32]byte {
	return sha256.Sum256(append([]byte("luma-selected-v1\x00"), digest[:]...))
}

func selectedIDs(ids []string) map[string]bool {
	if len(ids) == 0 || len(ids) > 100 {
		return nil
	}
	result := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !selectedMediaID.MatchString(id) || result[id] {
			return nil
		}
		result[id] = true
	}
	return result
}

func requestedScope(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	scope := r.Header.Values("X-Luma-Scope")
	if len(scope) == 0 {
		// Never promote a selected request to owner if an intermediary drops the header.
		return nil, r.ContentLength == 0 && len(r.TransferEncoding) == 0
	}
	if len(scope) != 1 || scope[0] != "selected" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Type") != "application/json" {
		return nil, false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	var ids []string
	start, e := d.Token()
	if e != nil || start != json.Delim('{') {
		return nil, false
	}
	field, e := d.Token()
	if e != nil || field != "ids" || d.Decode(&ids) != nil || selectedIDs(ids) == nil {
		return nil, false
	}
	end, e := d.Token()
	return ids, e == nil && end == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

const removeDeviceScope = `remove_device_scope BEFORE DELETE ON linked_devices
 BEGIN
 DELETE FROM guest_state WHERE device=OLD.id;
 DELETE FROM device_scopes WHERE device=OLD.id;
 END`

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
	if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS device_scopes(device INTEGER PRIMARY KEY,ids TEXT NOT NULL)`); e != nil {
		return nil, e
	}
	if e = initGuestState(tx); e != nil {
		return nil, e
	}
	// Revoke credentials and their private data atomically, including expiry pruning.
	if _, e = tx.Exec("CREATE TRIGGER IF NOT EXISTS " + removeDeviceScope); e != nil {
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
	streams  map[*deviceStream]struct{}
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
	rows, e := p.db.Query("SELECT d.id,d.expires,s.ids FROM linked_devices d LEFT JOIN device_scopes s ON s.device=d.id WHERE d.expires>? ORDER BY d.id", time.Now().Unix())
	if e != nil {
		w.WriteHeader(500)
		return
	}
	defer rows.Close()
	type linked struct {
		ID         int64 `json:"id"`
		Expires    int64 `json:"expires"`
		Restricted bool  `json:"restricted,omitempty"`
		Count      int   `json:"count,omitempty"`
	}
	result := []linked{}
	for rows.Next() {
		var v linked
		var scope sql.NullString
		if rows.Scan(&v.ID, &v.Expires, &scope) != nil {
			w.WriteHeader(500)
			return
		}
		if scope.Valid {
			var ids []string
			if json.Unmarshal([]byte(scope.String), &ids) != nil || selectedIDs(ids) == nil {
				w.WriteHeader(500)
				return
			}
			v.Restricted = true
			v.Count = len(ids)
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
		if r.Method != "POST" || origin == "" || code == "" || len(r.Header.Values("Origin")) != 1 || len(r.Header.Values("X-Luma-Device")) != 1 {
			w.WriteHeader(403)
			return
		}
		ids, valid := requestedScope(w, r)
		if !valid || (ids != nil && strings.HasPrefix(code, "disconnect")) {
			w.WriteHeader(400)
			return
		}
		p.Lock()
		defer p.Unlock()
		if code == "disconnect" {
			if _, e := p.db.Exec("DELETE FROM linked_devices"); e != nil {
				w.WriteHeader(500)
				return
			}
			p.stopStreams(0)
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
			p.stopStreams(id)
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
		digest := pending.digest
		if ids != nil {
			digest = selectedDigest(digest)
		}
		res, e := tx.Exec("INSERT INTO linked_devices(digest,expires) SELECT ?,? WHERE (SELECT count(*) FROM linked_devices)<?", digest[:], now.Add(30*24*time.Hour).Unix(), maxDevices)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			w.WriteHeader(409)
			return
		}
		if ids != nil {
			id, e := res.LastInsertId()
			if e != nil {
				w.WriteHeader(500)
				return
			}
			raw, _ := json.Marshal(ids)
			var active int
			if tx.QueryRow("SELECT count(*) FROM active WHERE id IN (SELECT value FROM json_each(?))", string(raw)).Scan(&active) != nil {
				w.WriteHeader(500)
				return
			}
			if active != len(ids) {
				w.WriteHeader(400)
				return
			}
			if _, e = tx.Exec("INSERT INTO device_scopes(device,ids) VALUES(?,?)", id, string(raw)); e != nil {
				w.WriteHeader(500)
				return
			}
			for _, mediaID := range ids {
				if _, e = tx.Exec("INSERT INTO guest_state(device,id) VALUES(?,?)", id, mediaID); e != nil {
					w.WriteHeader(500)
					return
				}
			}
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

type deviceStream struct {
	id     int64
	ctx    context.Context
	cancel context.CancelFunc
}

// Registration and revocation share the same lock. Never hold it while
// serving media or waiting on an upstream network connection.
func (p *pairing) authorize(ctx context.Context, digest, restricted [32]byte, stream bool) (int64, sql.NullString, *deviceStream, error) {
	if stream {
		p.Lock()
		defer p.Unlock()
	}
	var id, expires int64
	var scope sql.NullString
	err := p.db.QueryRowContext(ctx, `SELECT d.id,s.ids,d.expires FROM linked_devices d LEFT JOIN device_scopes s ON s.device=d.id
 WHERE d.expires>? AND ((d.digest=? AND s.device IS NULL) OR (d.digest=? AND s.device IS NOT NULL))`,
		time.Now().Unix(), digest[:], restricted[:]).Scan(&id, &scope, &expires)
	if err != nil || !stream {
		return id, scope, nil, err
	}
	if p.streams == nil {
		p.streams = make(map[*deviceStream]struct{})
	}
	live, cancel := context.WithDeadline(ctx, time.Unix(expires, 0))
	active := &deviceStream{id, live, cancel}
	p.streams[active] = struct{}{}
	return id, scope, active, nil
}

// Caller holds p.Mutex after deleting grants. Zero revokes all devices.
func (p *pairing) stopStreams(id int64) {
	for s := range p.streams {
		if id == 0 || s.id == id {
			s.cancel()
		}
	}
}
func (p *pairing) releaseStream(s *deviceStream) {
	s.cancel()
	p.Lock()
	delete(p.streams, s)
	p.Unlock()
}

// Local file reads do not automatically observe request cancellation.
type streamWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w streamWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w streamWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(b)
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
		restricted := selectedDigest(digest)
		stream := strings.HasPrefix(r.URL.Path, "/api/v1/media/")
		id, scope, active, e := p.authorize(r.Context(), digest, restricted, stream)
		if e == sql.ErrNoRows {
			w.WriteHeader(401)
			return
		}
		if e != nil {
			w.WriteHeader(500)
			return
		}
		if active != nil {
			defer p.releaseStream(active)
			r = r.WithContext(active.ctx)
			w = streamWriter{ResponseWriter: w, ctx: active.ctx}
		}
		if scope.Valid {
			var list []string
			if json.Unmarshal([]byte(scope.String), &list) != nil {
				w.WriteHeader(403)
				return
			}
			ids := selectedIDs(list)
			if ids == nil {
				w.WriteHeader(403)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, guestAccess{Device: id, IDs: ids}))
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
		if endpoint == "library" && r.Method == http.MethodGet && id > 0 {
			w.Header().Set("X-Luma-Device-ID", strconv.FormatInt(id, 10))
		}
		r.Host = "127.0.0.1:18096"
		r.Header.Del("Authorization")
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		next.ServeHTTP(w, r)
	})
}
