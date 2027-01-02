package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func deviceTestCert(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	return deviceTestIdentity(t, x509.ExtKeyUsageServerAuth, time.Now().Add(time.Hour))
}

func deviceTestIdentity(t *testing.T, usage x509.ExtKeyUsage, expiry time.Time) (string, string, *x509.CertPool) {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(10), NotBefore: time.Now().Add(-time.Minute), NotAfter: expiry, IPAddresses: []net.IP{net.ParseIP("192.168.80.10"), net.ParseIP("fd12::1")}, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	cert, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	key, e := x509.MarshalPKCS8PrivateKey(priv)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	save := func(name, kind string, data []byte) string {
		file := filepath.Join(dir, name)
		if e := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); e != nil {
			t.Fatal(e)
		}
		return file
	}
	roots := x509.NewCertPool()
	leaf, e := x509.ParseCertificate(cert)
	if e != nil {
		t.Fatal(e)
	}
	roots.AddCert(leaf)
	return save("cert.pem", "CERTIFICATE", cert), save("key.pem", "PRIVATE KEY", key), roots
}

type deviceTestConn struct{ net.Conn }

func (c deviceTestConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("192.168.80.12"), Port: 50999}
}

type deviceTestListener struct{ net.Listener }

func (l deviceTestListener) Accept() (net.Conn, error) {
	c, e := l.Listener.Accept()
	if e != nil {
		return nil, e
	}
	return deviceTestConn{c}, nil
}

func TestDeviceTLS(t *testing.T) {
	const addr = "192.168.80.10:18443"
	const allowed = "192.168.80.11, 192.168.80.12"
	cert, key, roots := deviceTestCert(t)
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:18097" || r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("Cookie") != "" {
			t.Error("incorrect downstream request")
		}
		w.WriteHeader(204)
	})
	for _, invalid := range []string{"0.0.0.0:1234", "127.0.0.1:1234", "192.168.80.10:443", "192.168.80.11:18443", "host:18443", "1.1.1.1:18443", "[::]:18443", "[::ffff:192.168.80.10]:18443"} {
		if _, e := deviceTLS(backend, invalid, allowed, cert, key); e == nil {
			t.Errorf("accepted invalid address %q", invalid)
		}
	}
	for _, peers := range []string{"", "0.0.0.0", "*", "192.168.80.0/24", "192.168.80.11,", "localhost", "127.0.0.1", "10.0.0.1,1.1.1.1", "fd12::3", "::ffff:192.168.80.11"} {
		if _, e := deviceTLS(backend, addr, peers, cert, key); e == nil {
			t.Errorf("accepted invalid peers %q", peers)
		}
	}
	if _, e := deviceTLS(backend, addr, allowed, cert, cert); e == nil {
		t.Fatal("accepted invalid key")
	}
	if _, e := deviceTLS(backend, "[fd12::1]:18443", "fd12::2", cert, key); e != nil {
		t.Fatal(e)
	}
	srv, e := deviceTLS(backend, addr, allowed, cert, key)
	if e != nil {
		t.Fatal(e)
	}
	check := func(route string, modify func(*http.Request), want int) {
		t.Helper()
		r := httptest.NewRequest("GET", route, nil)
		r.TLS = &tls.ConnectionState{}
		r.Host = addr
		r.RemoteAddr = "192.168.80.11:50003"
		r.Header.Set("Authorization", "Bearer synthetic")
		r.Header.Set("Cookie", "ignored=1")
		if modify != nil {
			modify(r)
		}
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s status %d", route, w.Code)
		}
	}
	for _, route := range []string{"/", "/login", "/api/v1/device", "/api/v1/queue", "/api/v1/plan", "/api/v1/%6cibrary", "/api/v1/media/../device", "/api/v1/media/a/b"} {
		check(route, nil, 403)
	}
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "X-Luma-Device", "Proxy-Authorization", "Origin"} {
		check("/api/v1/library", func(r *http.Request) { r.Header.Set(header, "fake") }, 403)
	}
	check("/api/v1/library", func(r *http.Request) { r.TLS = nil }, 403)
	check("/api/v1/library", func(r *http.Request) { r.Host = "127.0.0.1:18097" }, 403)
	check("/api/v1/library", func(r *http.Request) { r.RemoteAddr = "192.168.80.15:50003" }, 403)
	check("/api/v1/pair", func(r *http.Request) { r.Method = "POST" }, 204)
	check("/api/v1/media/demo", nil, 204)
	for _, permit := range []bool{false, true} {
		s, e := deviceTLS(backend, addr, allowed, cert, key)
		if e != nil {
			t.Fatal(e)
		}
		ln, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		if permit {
			ln = deviceTestListener{ln}
		}
		done := make(chan error, 1)
		go func() { done <- s.ServeTLS(ln, "", "") }()
		client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "192.168.80.10"}, DisableKeepAlives: true}}
		r, _ := http.NewRequest("GET", "https://"+ln.Addr().String()+"/api/v1/library", nil)
		r.Host = addr
		r.Header.Set("Authorization", "Bearer synthetic")
		resp, e := client.Do(r)
		if resp != nil {
			resp.Body.Close()
		}
		s.Close()
		if err := <-done; err != http.ErrServerClosed {
			t.Fatal(err)
		}
		if permit && (e != nil || resp.StatusCode != 204) {
			t.Fatalf("allowed TLS failed %v", e)
		}
		if !permit && e == nil {
			t.Fatal("unauthorized connection reached HTTP")
		}
	}
}

func TestDeviceCertificateRotation(t *testing.T) {
	const addr = "192.168.80.10:18443"
	const peer = "192.168.80.12"
	for _, tc := range []struct {
		usage      x509.ExtKeyUsage
		expiration time.Time
	}{
		{x509.ExtKeyUsageClientAuth, time.Now().Add(time.Hour)},
		{x509.ExtKeyUsageServerAuth, time.Now().Add(-10 * time.Second)},
	} {
		cert, key, _ := deviceTestIdentity(t, tc.usage, tc.expiration)
		if _, e := deviceTLS(http.NotFoundHandler(), addr, peer, cert, key); e == nil {
			t.Fatal("accepted expired or client-only certificate")
		}
	}
	_, _, old := deviceTestCert(t)
	cert, key, fresh := deviceTestCert(t)
	srv, e := deviceTLS(http.NotFoundHandler(), addr, peer, cert, key)
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(deviceTestListener{ln}, "", "") }()
	defer func() {
		srv.Close()
		if err := <-done; err != http.ErrServerClosed {
			t.Fatal(err)
		}
	}()
	for _, roots := range []*x509.CertPool{old, fresh} {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", ln.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "192.168.80.10"})
		if conn != nil {
			conn.Close()
		}
		if (err == nil) != (roots == fresh) {
			t.Fatalf("unexpected trust after rotation: %v", err)
		}
	}
}
