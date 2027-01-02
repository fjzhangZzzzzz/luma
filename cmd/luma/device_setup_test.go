package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeviceSetup(t *testing.T) {
	const addr = "192.168.80.10:18443"
	cert, key, _ := deviceTestCert(t)
	secure, err := deviceTLS(http.NotFoundHandler(), addr, "192.168.80.12", cert, key)
	if err != nil {
		t.Fatal(err)
	}
	der := secure.TLSConfig.Certificates[0].Certificate[0]
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("LUMA1 https://%s %x", addr, sha256.Sum256(der))
	handler := deviceSetup(http.NotFoundHandler(), secure)
	for _, tc := range []struct {
		name, method, site, query string
		admin, allowed            bool
	}{
		{"local admin", "GET", "same-origin", "", true, true},
		{"nonadmin", "GET", "same-origin", "", false, false},
		{"cross site", "GET", "cross-site", "", true, false},
		{"same site", "GET", "same-site", "", true, false},
		{"missing fetch metadata", "GET", "", "", true, false},
		{"query", "GET", "same-origin", "?x=1", true, false},
		{"empty query", "GET", "same-origin", "?", true, false},
		{"wrong method", "POST", "same-origin", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://127.0.0.1:18096/api/v1/review/device-setup"+tc.query, nil)
			r.RemoteAddr = "127.0.0.1:45678"
			if tc.admin {
				r = r.WithContext(context.WithValue(r.Context(), insightsAdmin{}, true))
			}
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if !tc.allowed {
				if w.Code < 400 || w.Code >= 500 || strings.Contains(w.Body.String(), "LUMA1") {
					t.Fatalf("expected rejection without profile, status %d", w.Code)
				}
				return
			}
			if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
			}
			var got struct {
				Profile string
				Expires int64
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Profile != want || got.Expires != leaf.NotAfter.Unix() {
				t.Fatal("profile or expiry does not match device TLS listener")
			}
		})
	}
}

func TestDeviceExpiryOnlyOnLocalLibrary(t *testing.T) {
	cert, key, _ := deviceTestCert(t)
	srv, err := deviceTLS(http.NotFoundHandler(), "192.168.80.10:18443", "192.168.80.12", cert, key)
	if err != nil {
		t.Fatal(err)
	}
	h := deviceSetup(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), srv)
	for _, admin := range []bool{true, false} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/library", nil)
		r.RemoteAddr = "127.0.0.1:45678"
		if admin {
			r = r.WithContext(context.WithValue(r.Context(), insightsAdmin{}, true))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if (w.Header().Get("X-Luma-Device-Expires") != "") != admin {
			t.Fatal("unexpected expiry disclosure")
		}
	}
}

func TestHouseholdDeviceHTTP(t *testing.T) {
	const addr, peer = "192.168.80.10:18098", "192.168.80.12"
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, tc := range [][5]string{
		{"", "0.0.0.0:18098", peer, "", ""},
		{"", "8.8.8.8:18098", peer, "", ""},
		{"", "[fd00::1]:18098", "fd00::2", "", ""},
		{"", addr, "", "", ""},
		{"", addr, "8.8.8.8", "", ""},
		{addr, addr, peer, "", ""},
		{"", addr, peer, "cert", ""},
		{"", addr, peer, "", "key"},
	} {
		if _, err := deviceServer(backend, tc[0], tc[1], tc[2], tc[3], tc[4]); err == nil {
			t.Fatalf("accepted %v", tc)
		}
	}
	srv, err := deviceServer(backend, "", addr, peer, "", "")
	if err != nil || srv.TLSConfig != nil {
		t.Fatal("expected plain HTTP", err)
	}
	for _, tc := range []struct {
		ip, path string
		status   int
	}{
		{peer, "library", 204}, {"192.168.80.13", "library", 403}, {peer, "review/device-setup", 403},
	} {
		r := httptest.NewRequest("GET", "/api/v1/"+tc.path, nil)
		r.Host, r.RemoteAddr = addr, tc.ip+":1234"
		w := httptest.NewRecorder()
		srv.Handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%v got %d", tc, w.Code)
		}
	}
	h := deviceSetup(backend, srv)
	for _, path := range []string{"library", "review/device-setup"} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/"+path, nil)
		r.RemoteAddr = "127.0.0.1:45678"
		r = r.WithContext(context.WithValue(r.Context(), insightsAdmin{}, true))
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if path == "library" {
			if w.Header().Get("X-Luma-Device-Scheme") != "http" || w.Header().Get("X-Luma-Device-Expires") != "" {
				t.Fatal("unexpected HTTP setup headers")
			}
		} else if strings.TrimSpace(w.Body.String()) != `{"expires":0,"profile":"LUMA1 http://192.168.80.10:18098 -"}` {
			t.Fatal("unexpected HTTP setup profile")
		}
	}
}
