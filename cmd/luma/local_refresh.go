package main

import (
	"io"
	"net/http"
	"sync/atomic"
)

// 此入口独立于 HTTPS、容器和已配对设备的处理器。
// 调用方不能提供路径，只能重新扫描最初打开的目录。
func localRefresh(next http.Handler, refresh func() bool) http.Handler {
	var busy atomic.Bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/library/rescan" {
			if r.URL.Path == "/api/v1/library" && localAdminRequest(r) {
				w.Header().Set("X-Luma-Local-Rescan", "1")
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !localJSONPost(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2))
		if err != nil || string(body) != "{}" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !busy.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		defer busy.Store(false)
		if !refresh() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
