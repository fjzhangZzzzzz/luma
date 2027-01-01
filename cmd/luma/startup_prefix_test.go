package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartupPrefixScoped(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789ABC"), 700000)
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.ServeContent(w, r, "test.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer origin.Close()
	target, _ := url.Parse(origin.URL)
	open := strmProxy(target, nil)
	for session := int32(1); session <= 2; session++ {
		ctx, cancel := context.WithCancel(context.Background())
		timing := &startupTiming{started: time.Now()}
		p := &startupPrefix{ctx: ctx, timing: timing}
		read := func(off, limit int) {
			req := httptest.NewRequest("GET", "/media", nil).WithContext(context.WithValue(ctx, prefixKey{}, p))
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", off))
			rec := httptest.NewRecorder()
			timing.requests.Add(1)
			open(&stopAfter{rec, limit}, req)
			if rec.Code != 206 || rec.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", off, len(data)-1, len(data)) || !bytes.Equal(rec.Body.Bytes(), data[off:off+limit]) {
				t.Fatalf("invalid range at %d length %d status %d", off, rec.Body.Len(), rec.Code)
			}
		}
		read(0, 4096)
		read(len(data)-1200, 1200)
		read(423123, 64000)
		read(128, 5000)
		read(5500000, len(data)-5500000)
		if calls.Load() != session*2 || !p.done || p.data != nil {
			t.Fatal(calls.Load(), p.done, len(p.data))
		}
		if !strings.Contains(timing.header(), `reads;desc="2", prefix_hit;desc="3", prefix_cold;desc="1", prefix_busy;desc="0", prefix_outside;desc="1", prefix_disabled;desc="0", prefix_other;desc="0"`) {
			t.Fatal(timing.header())
		}
		cancel()
		p.close()
	}
}

type stopAfter struct {
	*httptest.ResponseRecorder
	left int
}

func (s *stopAfter) Write(b []byte) (int, error) {
	n := min(s.left, len(b))
	s.left -= n
	s.ResponseRecorder.Write(b[:n])
	if n < len(b) {
		return n, io.ErrClosedPipe
	}
	return n, nil
}

func TestPrefixMissDiagnostics(t *testing.T) {
	timing := &startupTiming{started: time.Now()}
	p := &startupPrefix{ctx: t.Context(), timing: timing}
	miss := func(method, rg string) {
		t.Helper()
		r := httptest.NewRequest(method, "/private-file?sign=private-key", nil)
		r.Header.Set("Range", rg)
		if p.serve(httptest.NewRecorder(), r, func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected source open") }) {
			t.Fatal("unexpected hit")
		}
	}
	miss("HEAD", "")
	miss("GET", "bytes=123456-234567")
	miss("GET", "bytes=123456789-")
	miss("GET", "bytes=123456-")
	p.mu.Lock()
	miss("GET", "bytes=0-")
	p.mu.Unlock()
	p.close()
	miss("GET", "bytes=0-")
	header := timing.header()
	if !strings.Contains(header, `prefix_hit;desc="0", prefix_cold;desc="1", prefix_busy;desc="1", prefix_outside;desc="1", prefix_disabled;desc="1", prefix_other;desc="2"`) || strings.Contains(header, "private") || strings.Contains(header, "123456") || strings.Contains(header, "bytes=") {
		t.Fatalf("unexpected diagnostics %q", header)
	}
}

// Exercise an actual TCP close during probing, followed by a tail lookup
// and a second read near the beginning on a fresh connection.
func TestLoopbackPrefixReopen(t *testing.T) {
	data := bytes.Repeat([]byte("synthetic-video"), 1100000)
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.ServeContent(w, r, "test.mkv", time.Time{}, bytes.NewReader(data))
	}))
	defer origin.Close()
	target, _ := url.Parse(origin.URL)
	timing := &startupTiming{started: time.Now()}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	proxy := strmProxy(target, nil)
	firstDone := make(chan struct{})
	source, stop, err := loopbackMedia(ctx, func(w http.ResponseWriter, r *http.Request) {
		proxy(w, r)
		if r.Header.Get("Range") == "bytes=0-" {
			close(firstDone)
		}
	}, timing)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	read := func(off, n int) {
		req, err := http.NewRequestWithContext(ctx, "GET", source, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", off))
		req.Close = true
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got := make([]byte, n)
		if _, err = io.ReadFull(res.Body, got); err != nil || res.StatusCode != 206 || !bytes.Equal(got, data[off:off+n]) {
			t.Fatal("incorrect partial response", err)
		}
	}
	read(0, 4096)
	read(len(data)-1200, 1200)
	select {
	case <-firstDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	read(423123, 64000)
	if calls.Load() != 2 || timing.prefix.hit.Load() != 1 {
		t.Fatalf("upstream=%d %s", calls.Load(), timing.header())
	}
}

func TestPrefixForwardsShortProbeBeforeNextRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	p := &startupPrefix{ctx: ctx, body: reader, cancel: cancel, size: 65536}
	defer p.close()
	go func() { _, _ = writer.Write(bytes.Repeat([]byte{7}, 4096)) }()
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		defer close(done)
		p.copy(&stopAfter{rec, 1024}, httptest.NewRequestWithContext(ctx, "GET", "/", nil), 0)
	}()
	select {
	case <-done:
		if rec.Body.Len() != 1024 || len(p.data) != 4096 {
			t.Fatal("probe was not forwarded and retained")
		}
	case <-time.After(2 * time.Second):
		writer.Close()
		<-done
		t.Fatal("forwarding blocked waiting for the next upstream packet")
	}
}
