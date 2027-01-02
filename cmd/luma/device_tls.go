package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"
)

func privateDeviceIP(ip netip.Addr) bool {
	return ip.IsPrivate() && ip.IsGlobalUnicast() && !ip.Is4In6() && ip.Zone() == ""
}

// Keep the LAN listener separate from the browser. Its only downstream
// handler is pairing.device, which still authenticates every linked request.
func deviceTLS(backend http.Handler, addr, allowed, certFile, keyFile string) (*http.Server, error) {
	return deviceServer(backend, addr, "", allowed, certFile, keyFile)
}

func deviceServer(backend http.Handler, addr, plainAddr, allowed, certFile, keyFile string) (*http.Server, error) {
	invalid := errors.New("invalid device listener configuration")
	plain := plainAddr != ""
	if plain {
		if addr != "" || certFile != "" || keyFile != "" {
			return nil, invalid
		}
		addr = plainAddr
	}
	bind, e := netip.ParseAddrPort(addr)
	if backend == nil || e != nil || bind.String() != addr || !privateDeviceIP(bind.Addr()) || bind.Port() < 1024 || (plain && !bind.Addr().Is4()) {
		return nil, invalid
	}
	peers := map[netip.Addr]bool{}
	for _, v := range strings.Split(allowed, ",") {
		ip, e := netip.ParseAddr(strings.TrimSpace(v))
		if e != nil || !privateDeviceIP(ip) || ip.Is4() != bind.Addr().Is4() {
			return nil, invalid
		}
		peers[ip] = true
	}
	var config *tls.Config
	if !plain {
		cert, e := tls.LoadX509KeyPair(certFile, keyFile)
		if e != nil {
			return nil, invalid
		}
		leaf, e := x509.ParseCertificate(cert.Certificate[0])
		now := time.Now()
		if e != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || leaf.VerifyHostname(bind.Addr().String()) != nil {
			return nil, invalid
		}
		// Match the Android pinned-leaf verifier before accepting a listener.
		if len(leaf.ExtKeyUsage)+len(leaf.UnknownExtKeyUsage) > 0 &&
			!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) &&
			!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny) {
			return nil, invalid
		}
		config = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	permitted := func(remote string) bool {
		peer, e := netip.ParseAddrPort(remote)
		return e == nil && peers[peer.Addr()]
	}
	srv := &http.Server{
		Addr: addr, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
		TLSConfig: config,
		// StateNew runs before the TLS handshake, including on keep-alive servers.
		ConnState: func(c net.Conn, state http.ConnState) {
			if state == http.StateNew && !permitted(c.RemoteAddr().String()) {
				c.Close()
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if (r.TLS == nil) != plain || !permitted(r.RemoteAddr) || r.Host != addr || !deviceRoute(r) {
				w.WriteHeader(403)
				return
			}
			for name := range r.Header {
				h := strings.ToLower(name)
				if h == "origin" || h == "forwarded" || h == "x-real-ip" || h == "via" || h == "x-original-url" || h == "x-rewrite-url" || h == "x-luma-device" || strings.HasPrefix(h, "x-forwarded-") || strings.HasPrefix(h, "proxy-") {
					w.WriteHeader(403)
					return
				}
			}
			req := r.Clone(r.Context())
			req.Host = "127.0.0.1:18097"
			req.Header.Del("Cookie")
			backend.ServeHTTP(w, req)
		}),
	}
	return srv, nil
}

func deviceRoute(r *http.Request) bool {
	u := r.URL
	if u.IsAbs() || u.Host != "" || u.RawPath != "" || path.Clean(u.Path) != u.Path || !strings.HasPrefix(u.Path, "/api/v1/") {
		return false
	}
	endpoint := strings.TrimPrefix(u.Path, "/api/v1/")
	switch r.Method {
	case "POST":
		return endpoint == "pair" || endpoint == "state" || endpoint == "linked"
	case "GET", "HEAD":
		if endpoint == "recommendations" {
			return r.Method == "GET"
		}
		if endpoint == "library" || endpoint == "state" || endpoint == "linked" {
			return true
		}
		group, id, ok := strings.Cut(endpoint, "/")
		return ok && (group == "media" || group == "poster" || group == "backdrop") && id != "" && !strings.ContainsAny(id, "/%\\")
	}
	return false
}
