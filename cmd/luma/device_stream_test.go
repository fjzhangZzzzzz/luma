package main

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDeviceStreamRevocation(t *testing.T) {
	for _, action := range []string{"disconnect:1", "disconnect", "expire"} {
		t.Run(action, func(t *testing.T) {
			db, err := openStore(":memory:", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			p, err := loadPairing(db)
			if err != nil {
				t.Fatal(err)
			}
			media := identify("Local", "synthetic", "sample.mp4")
			endpoint := "http://127.0.0.1:18097/api/v1/media/" + media
			var expiry time.Time
			for i, token := range []string{"guest", "owner"} {
				digest := sha256.Sum256([]byte(token))
				expires := time.Now().Add(time.Hour).Unix()
				if i == 0 {
					digest = selectedDigest(digest)
					if action == "expire" {
						expires = time.Now().Unix() + 2
						expiry = time.Unix(expires, 0)
					}
				}
				if _, err = db.Exec("INSERT INTO linked_devices(id,digest,expires) VALUES(?,?,?)", i+1, digest[:], expires); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Exec("INSERT INTO device_scopes VALUES(1,json_array(?))", media); err != nil {
				t.Fatal(err)
			}
			req := func(token string) *http.Request {
				r := httptest.NewRequestWithContext(t.Context(), "GET", endpoint, nil)
				r.Header.Set("Authorization", "Bearer "+token)
				return r
			}
			type writeResult struct {
				n    int
				err  error
				body string
			}
			type stream struct {
				ctx    context.Context
				finish chan struct{}
				result chan writeResult
			}
			start := func(token string) stream {
				t.Helper()
				ready := make(chan context.Context, 1)
				finish := make(chan struct{})
				result := make(chan writeResult, 1)
				w := httptest.NewRecorder()
				var n int
				var writeErr error
				h := p.device(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, e := w.Write([]byte("first")); e != nil {
						t.Error(e)
					}
					ready <- r.Context()
					select {
					case <-finish:
					case <-t.Context().Done():
						return
					}
					n, writeErr = w.Write([]byte("second"))
				}))
				go func() { h.ServeHTTP(w, req(token)); result <- writeResult{n, writeErr, w.Body.String()} }()
				select {
				case ctx := <-ready:
					return stream{ctx, finish, result}
				case <-result:
					t.Fatal("stream rejected before first write")
				case <-time.After(3 * time.Second):
					t.Fatal("stream failed to start")
				}
				return stream{}
			}
			guest := start("guest")
			other := start("owner")
			if action != "expire" {
				r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/device", nil)
				r.Header.Set("Origin", "http://127.0.0.1:18096")
				r.Header.Set("X-Luma-Device", action)
				w := httptest.NewRecorder()
				p.web(http.NotFoundHandler()).ServeHTTP(w, r)
				if w.Code != 204 {
					t.Fatal("revocation failed", w.Code)
				}
			}
			check := func(s stream, token string, revoked bool) {
				t.Helper()
				if revoked {
					select {
					case <-s.ctx.Done():
						if action == "expire" && time.Now().Before(expiry) {
							t.Fatal("stream cancelled before expiry")
						}
					case <-time.After(4 * time.Second):
						t.Fatal("open stream not cancelled", token)
					}
				} else if s.ctx.Err() != nil {
					t.Fatal("unrelated stream cancelled")
				}
				close(s.finish)
				select {
				case got := <-s.result:
					if revoked {
						if got.n != 0 || got.err == nil || got.body != "first" {
							t.Fatal("revoked write reached client", got)
						}
					} else if got.n != 6 || got.err != nil || got.body != "firstsecond" {
						t.Fatal("unrelated stream interrupted", got)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("stream did not finish")
				}
				w := httptest.NewRecorder()
				p.device(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, req(token))
				if revoked && w.Code != 401 || !revoked && w.Code != 204 {
					t.Fatal("unexpected retry status", token, w.Code)
				}
			}
			check(guest, "guest", true)
			check(other, "owner", action == "disconnect")
			p.Lock()
			remaining := len(p.streams)
			p.Unlock()
			if remaining != 0 {
				t.Fatalf("%d stream registrations survived completion", remaining)
			}
		})
	}
}
