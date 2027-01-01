package main

import (
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
)

func TestAccess(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "sample")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e = f.WriteString("012345"); e != nil {
		t.Fatal(e)
	}
	h := handler(netip.MustParseAddr("192.168.1.2"), "/sample", f)
	for _, c := range []struct {
		method, ip, path string
		status           int
	}{
		{"GET", "192.168.1.2:40", "/sample", 206},
		{"GET", "192.168.1.3:40", "/sample", 404},
		{"GET", "192.168.1.2:40", "/wrong", 404},
		{"POST", "192.168.1.2:40", "/sample", 404},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.RemoteAddr = c.ip
		r.Header.Set("Range", "bytes=1-3")
		r.Header.Set("X-Forwarded-For", "192.168.1.2")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.status || c.status == 206 && w.Body.String() != "123" {
			t.Fatal(c, w.Code)
		}
	}
}
