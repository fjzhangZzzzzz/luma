package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
		p := &startupPrefix{ctx: ctx}
		read := func(off, limit int) {
			req := httptest.NewRequest("GET", "/media", nil).WithContext(context.WithValue(ctx, prefixKey{}, p))
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", off))
			rec := httptest.NewRecorder()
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
