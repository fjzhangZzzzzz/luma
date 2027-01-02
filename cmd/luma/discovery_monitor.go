package main

import (
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

type discoveryStatus struct {
	Running  bool     `json:"running"`
	Finished int64    `json:"finished"`
	Interval int64    `json:"interval"`
	Failed   []string `json:"failed"`
}

type discoveryMonitor struct {
	mu         sync.Mutex
	interval   time.Duration
	run        func(bool) []string
	status     discoveryStatus
	lastManual time.Time
}

// Scheduled and manual refresh share one writer. Never expose endpoint names,
// paths, raw provider errors or credentials in the browser.
func (m *discoveryMonitor) poll(reload, manual bool) int {
	m.mu.Lock()
	if m.status.Running {
		m.mu.Unlock()
		return 409
	}
	if manual {
		if time.Since(m.lastManual) < time.Minute {
			m.mu.Unlock()
			return 429
		}
		m.lastManual = time.Now()
	}
	m.status.Running = true
	m.mu.Unlock()
	failed := m.run(reload)
	m.mu.Lock()
	m.status = discoveryStatus{Finished: time.Now().UnixMilli(), Interval: int64(m.interval / time.Second), Failed: failed}
	m.mu.Unlock()
	return 200
}

func (m *discoveryMonitor) wrap(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library" && privateReview(r) {
			w.Header().Set("X-Luma-Discovery", "1")
		}
		next.ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/v1/review/discovery", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) {
			w.WriteHeader(403)
			return
		}
		if r.Method != "GET" {
			if !localJSONPost(r) {
				w.WriteHeader(403)
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
			var confirm bool
			fields := map[string]any{"confirm": &confirm}
			if !advisorObject(d, fields) || !confirm || d.Decode(new(any)) != io.EOF {
				w.WriteHeader(400)
				return
			}
			if status := m.poll(true, true); status != 200 {
				w.WriteHeader(status)
				return
			}
		}
		m.mu.Lock()
		snapshot := m.status
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(snapshot)
	})
	return mux
}
