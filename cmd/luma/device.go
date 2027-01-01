package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math/big"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// One linked device per library. Only the credential digest survives restart.
func loadPairing(db *sql.DB) (*pairing, error) {
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS paired_device(id INTEGER PRIMARY KEY CHECK(id=1), digest BLOB NOT NULL, expires INTEGER NOT NULL)"); err != nil {
		return nil, err
	}
	p := &pairing{db: db}
	var expires int64
	err := db.QueryRow("SELECT digest,expires FROM paired_device WHERE id=1").Scan(&p.digest, &expires)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	p.until = time.Unix(expires, 0)
	return p, nil
}

type pairing struct {
	sync.Mutex
	db             *sql.DB
	digest         []byte
	pending, code  string
	expires, until time.Time
	attempts       int
}

func (p *pairing) web(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/device" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != "127.0.0.1:18096" || r.Method != "POST" || r.Header.Get("Origin") != "http://127.0.0.1:18096" || r.Header.Get("X-Luma-Device") == "" {
			w.WriteHeader(403)
			return
		}
		p.Lock()
		defer p.Unlock()
		code := r.Header.Get("X-Luma-Device")
		if code == "disconnect" {
			if p.db != nil {
				if _, err := p.db.Exec("DELETE FROM paired_device"); err != nil {
					w.WriteHeader(500)
					return
				}
			}
			p.digest = nil
			p.pending = ""

			p.code = ""
			w.WriteHeader(204)
			return
		}
		if p.pending == "" || !time.Now().Before(p.expires) || p.attempts >= 5 || code != p.code {
			p.attempts++
			w.WriteHeader(403)
			return
		}
		until := time.Now().Add(30 * 24 * time.Hour)
		digest := sha256.Sum256([]byte(p.pending))
		if p.db != nil {
			if _, err := p.db.Exec("INSERT OR REPLACE INTO paired_device VALUES(1,?,?)", digest[:], until.Unix()); err != nil {
				w.WriteHeader(500)
				return
			}
		}
		p.digest = digest[:]
		p.pending = ""
		p.code = ""
		p.until = until
		w.WriteHeader(204)
	})
}

func (p *pairing) device(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != "127.0.0.1:18097" || r.Header.Get("Origin") != "" || !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/api/v1/pair" && r.Method == "POST" && r.Header.Get("X-Luma-Pair") == "start" {
			p.Lock()
			defer p.Unlock()
			if p.pending != "" && time.Until(p.expires) > 110*time.Second {
				w.WriteHeader(429)
				return
			}
			n, e := rand.Int(rand.Reader, big.NewInt(1000000))
			if e != nil {
				w.WriteHeader(500)
				return
			}
			p.code = fmt.Sprintf("%06d", n.Int64())
			p.pending = rand.Text()
			p.expires = time.Now().Add(2 * time.Minute)
			p.attempts = 0
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"code":%q,"token":%q}`, p.code, p.pending)
			return
		}
		p.Lock()
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(token))
		ok := bearer && token != "" && time.Now().Before(p.until) && string(digest[:]) == string(p.digest)
		p.Unlock()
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
		if path.Clean(r.URL.Path) != r.URL.Path || r.URL.RawPath != "" || (endpoint != "library" && endpoint != "state" && group != "media" && group != "poster" && group != "backdrop") {
			w.WriteHeader(403)
			return
		}
		r.Host = "127.0.0.1:18096"
		r.Header.Del("Authorization")
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		next.ServeHTTP(w, r)
	})
}
