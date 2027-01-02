package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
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
	mu           sync.Mutex
	interval     time.Duration
	run          func(bool) []string
	status       discoveryStatus
	lastManual   time.Time
	retryListing func() error
	generation   uint64
}

// 定时刷新和手动刷新共用一个写入入口。浏览器端不得显示端点名称、
// 路径、服务商原始错误或凭据。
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
	m.generation++
	generation := m.generation
	m.mu.Unlock()
	failed := m.run(reload)
	m.mu.Lock()
	m.status = discoveryStatus{Finished: time.Now().UnixMilli(), Interval: int64(m.interval / time.Second), Failed: failed}
	m.mu.Unlock()
	if !manual && m.retryListing != nil && m.interval > 2*time.Minute && slices.Contains(failed, "listing:unavailable") {
		time.AfterFunc(2*time.Minute, func() { m.retryUnavailableListing(generation) })
	}
	return 200
}

// 仅为单一发行页补查一次。期间发起过新刷新时，旧结果已经失效。
func (m *discoveryMonitor) retryUnavailableListing(generation uint64) {
	m.mu.Lock()
	if m.generation != generation || m.status.Running || !slices.Contains(m.status.Failed, "listing:unavailable") {
		m.mu.Unlock()
		return
	}
	m.status.Running = true
	m.mu.Unlock()
	err := m.retryListing()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.Index(m.status.Failed, "listing:unavailable")
	failed := slices.Delete(slices.Clone(m.status.Failed), i, i+1)
	if err != nil {
		failed = append(failed, discoveryFailure("listing", err))
	}
	m.status.Failed = failed
	m.status.Running = false
	m.status.Finished = time.Now().UnixMilli()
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
