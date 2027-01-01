package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FFmpeg may inspect the end of a remote container and then reopen its
// beginning several times. Keep the original reader within one transcode.
// No bytes are fetched until a request needs them.
const prefixLimit = 8 << 20

// Count one outcome per STRM loopback request. Never retain a URL, Range,
// object size or media identifier in the startup diagnostics.
type prefixStats struct {
	hit, cold, busy, outside, disabled, other atomic.Int64
}

func (s *prefixStats) header() string {
	return fmt.Sprintf(`, prefix_hit;desc="%d", prefix_cold;desc="%d", prefix_busy;desc="%d", prefix_outside;desc="%d", prefix_disabled;desc="%d", prefix_other;desc="%d"`,
		s.hit.Load(), s.cold.Load(), s.busy.Load(), s.outside.Load(), s.disabled.Load(), s.other.Load())
}

type prefixKey struct{}
type startupPrefix struct {
	mu     sync.Mutex
	ctx    context.Context
	timing *startupTiming
	done   bool
	data   []byte
	body   io.ReadCloser
	size   int64
	cancel context.CancelFunc
	idle   *time.Timer
}

func (p *startupPrefix) closeLocked() {
	if p.idle != nil {
		p.idle.Stop()
	}
	if p.cancel != nil {
		p.cancel()
	}
	if p.body != nil {
		p.body.Close()
	}
	p.body = nil
	p.data = nil
	p.done = true
}
func (p *startupPrefix) close() { p.mu.Lock(); defer p.mu.Unlock(); p.closeLocked() }

func (p *startupPrefix) serve(w http.ResponseWriter, r *http.Request, open http.HandlerFunc) bool {
	if r.Method != "GET" {
		if p.timing != nil {
			p.timing.prefix.other.Add(1)
		}
		return false
	}
	raw := r.Header.Get("Range")
	off, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(raw, "bytes="), "-"), 10, 64)
	if err != nil || off < 0 || raw != fmt.Sprintf("bytes=%d-", off) {
		if p.timing != nil {
			p.timing.prefix.other.Add(1)
		}
		return false
	}
	if off >= prefixLimit {
		if p.timing != nil {
			p.timing.prefix.outside.Add(1)
		}
		return false
	}
	if !p.mu.TryLock() {
		if p.timing != nil {
			p.timing.prefix.busy.Add(1)
		}
		return false
	}
	defer p.mu.Unlock()
	if p.done || r.Context().Err() != nil {
		if p.timing != nil {
			p.timing.prefix.disabled.Add(1)
		}
		return false
	}
	if p.body == nil {
		if p.timing != nil {
			p.timing.prefix.cold.Add(1)
		}
		if off != 0 {
			return false
		}
		ctx, cancel := context.WithCancel(p.ctx)
		p.cancel = cancel
		dst := &prefixResponse{ResponseWriter: w, p: p, request: r}
		open(dst, r.WithContext(ctx))
		if p.body == nil {
			p.closeLocked()
		}
		return true
	}
	if off >= p.size || !p.idle.Stop() {
		if p.timing != nil {
			p.timing.prefix.disabled.Add(1)
		}
		return false
	}
	if err := p.fill(int(off), int(off)); err != nil {
		if p.timing != nil {
			p.timing.prefix.disabled.Add(1)
		}
		p.closeLocked()
		return false
	}
	if p.timing != nil {
		p.timing.prefix.hit.Add(1)
		p.timing.requests.Add(-1)
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, p.size-1, p.size))
	w.Header().Set("Content-Length", strconv.FormatInt(p.size-off, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	w.WriteHeader(http.StatusPartialContent)
	p.copy(w, r, int(off))
	return true
}

// Only the STRM handler can transfer ownership of its validated response.
type prefixResponse struct {
	http.ResponseWriter
	p       *startupPrefix
	request *http.Request
}

func (w *prefixResponse) take(res *http.Response) bool {
	n := res.ContentLength
	if res.StatusCode != 206 || n <= 0 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-%d/%d", n-1, n) {
		return false
	}
	w.p.size = n
	w.p.body = res.Body
	w.p.copy(w.ResponseWriter, w.request, 0)
	return true
}
func (p *startupPrefix) fill(minimum, end int) error {
	if len(p.data) >= minimum {
		return nil
	}
	// Bound stalled reads after the demuxer has disconnected.
	deadline := time.AfterFunc(30*time.Second, p.cancel)
	defer deadline.Stop()
	for len(p.data) < minimum {
		start := len(p.data)
		n, err := p.body.Read(p.data[start:end])
		p.data = p.data[:start+n]
		if err != nil && len(p.data) < minimum {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}
func (p *startupPrefix) copy(w http.ResponseWriter, r *http.Request, pos int) {
	limit := int(min(int64(prefixLimit), p.size))
	if p.data == nil {
		p.data = make([]byte, 0, limit)
	}
	for pos < limit {
		if r.Context().Err() != nil {
			break
		}
		end := min(pos+32768, limit)
		// Send available bytes immediately, even if the next upstream packet stalls.
		if err := p.fill(pos+1, end); err != nil {
			p.closeLocked()
			return
		}
		end = min(end, len(p.data))
		if _, err := w.Write(p.data[pos:end]); err != nil {
			break
		}
		pos = end
	}
	if pos == limit && p.size > int64(limit) {
		p.data = nil
		stop := context.AfterFunc(r.Context(), p.cancel)
		io.Copy(w, p.body)
		stop()
		p.closeLocked()
		return
	}
	p.idle = time.AfterFunc(15*time.Second, p.close)
}
