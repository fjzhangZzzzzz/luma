package main

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A single user can link one active TV at a time. All credentials die on restart.
type pairing struct {
	sync.Mutex
	pending, code, active string
	expires, until        time.Time
	attempts              int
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
			p.pending = ""
			p.active = ""
			p.code = ""
			w.WriteHeader(204)
			return
		}
		if p.pending == "" || !time.Now().Before(p.expires) || p.attempts >= 5 || code != p.code {
			p.attempts++
			w.WriteHeader(403)
			return
		}
		p.active = p.pending
		p.pending = ""
		p.code = ""
		p.until = time.Now().Add(12 * time.Hour)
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
		ok := p.active != "" && time.Now().Before(p.until) && r.Header.Get("Authorization") == "Bearer "+p.active
		p.Unlock()
		if !ok {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/v1/linked" {
			w.WriteHeader(204)
			return
		}
		r.Host = "127.0.0.1:18096"
		r.Header.Del("Authorization")
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		next.ServeHTTP(w, r)
	})
}
