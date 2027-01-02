package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Validate staged files with the actual listener checks. No bind, pairing,
// database initialization or network access is needed for this command.
func checkDeviceTLS(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("check-device-tls", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addr := flags.String("device-https", "", "")
	peers := flags.String("device-allow", "", "")
	cert := flags.String("device-cert", "", "")
	key := flags.String("device-key", "", "")
	days := flags.Int("min-days", 0, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *days < 0 || *days > 36500 {
		return errors.New("usage: luma check-device-tls -device-https IP:PORT -device-allow IP[,IP] -device-cert CERT -device-key KEY [-min-days DAYS]")
	}
	srv, err := deviceTLS(http.NotFoundHandler(), *addr, *peers, *cert, *key)
	if err != nil {
		return err
	}
	der := srv.TLSConfig.Certificates[0].Certificate[0]
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return errors.New("invalid device certificate")
	}
	if time.Until(leaf.NotAfter) < time.Duration(*days)*24*time.Hour {
		return errors.New("device certificate expires before the required lifetime")
	}
	return json.NewEncoder(out).Encode(map[string]any{"expires": leaf.NotAfter.Unix(), "sha256": fmt.Sprintf("%x", sha256.Sum256(der))})
}
