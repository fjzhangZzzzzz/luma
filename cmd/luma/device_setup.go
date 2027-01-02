package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

func deviceSetup(next http.Handler, secure *http.Server) http.Handler {
	der := secure.TLSConfig.Certificates[0].Certificate[0]
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return next
	}
	profile := fmt.Sprintf("LUMA1 https://%s %x", secure.Addr, sha256.Sum256(der))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/review/device-setup" {
			if r.URL.Path == "/api/v1/library" && r.Method == "GET" && privateReview(r) {
				w.Header().Set("X-Luma-Device-Setup", "1")
				w.Header().Set("X-Luma-Device-Expires", strconv.FormatInt(leaf.NotAfter.Unix(), 10))
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || r.Method != "GET" || r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"profile": profile, "expires": leaf.NotAfter.Unix()})
	})
}
