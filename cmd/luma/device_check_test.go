package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestCheckDeviceTLS(t *testing.T) {
	cert, key, _ := deviceTestCert(t)
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	const addr = "192.168.80.10:18443"
	const peer = "192.168.80.11"
	args := func(bind, allowed, keyFile string, extra ...string) []string {
		return append([]string{"-device-https", bind, "-device-allow", allowed, "-device-cert", cert, "-device-key", keyFile}, extra...)
	}
	want := map[string]any{"expires": float64(leaf.NotAfter.Unix()), "sha256": fmt.Sprintf("%x", sha256.Sum256(leaf.Raw))}
	for _, valid := range [][]string{args(addr, peer, key), args("[fd12::1]:18443", "fd12::2", key, "-min-days", "0")} {
		var out bytes.Buffer
		if err := checkDeviceTLS(valid, &out); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Error("expected only the leaf expiry and SHA-256 fingerprint")
		}
	}
	_, otherKey, _ := deviceTestCert(t)
	for name, invalid := range map[string][]string{
		"missing arguments": nil,
		"invalid port":      args("192.168.80.10:443", peer, key),
		"wrong SAN":         args("192.168.80.12:18443", peer, key),
		"invalid peer":      args(addr, "192.168.80.0/24", key),
		"mismatched key":    args(addr, peer, otherKey),
		"short lifetime":    args(addr, peer, key, "-min-days", "1"),
		"negative days":     args(addr, peer, key, "-min-days", "-1"),
		"unknown flag":      args(addr, peer, key, "-unknown"),
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := checkDeviceTLS(invalid, &out); err == nil || out.Len() != 0 {
				t.Error("expected an error and no certificate report")
			}
		})
	}
}
