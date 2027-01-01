// Command fixture serves a single synthetic test clip to one LAN peer for five minutes.
package main

import (
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

const clip = "android/src/debug/assets/probe-3840x2160-libx265-yuv420p10le.mp4"

func handler(peer netip.Addr, route string, f *os.File) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || addr.Addr() != peer || r.URL.Path != route || (r.Method != "GET" && r.Method != "HEAD") {
			http.NotFound(w, r)
			return
		}
		log.Printf("fixture request range=%t", r.Header.Get("Range") != "")
		info, err := f.Stat()
		if err != nil {
			http.Error(w, "fixture unavailable", 503)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "clip.mp4", info.ModTime(), io.NewSectionReader(f, 0, info.Size()))
	})
}
func main() {
	bind := flag.String("bind", "", "private IPv4 interface")
	device := flag.String("device", "", "TV private IPv4 address")
	flag.Parse()
	host, e := netip.ParseAddr(*bind)
	peer, err := netip.ParseAddr(*device)
	if e != nil || err != nil || !host.Is4() || !peer.Is4() || !host.IsPrivate() || !peer.IsPrivate() || host == peer {
		log.Fatal("two different private IPv4 addresses required")
	}
	f, err := os.Open(clip)
	if err != nil {
		log.Fatal("generate fixtures first")
	}
	defer f.Close()
	l, err := net.Listen("tcp4", host.String()+":0")
	if err != nil {
		log.Fatal("bind failed")
	}
	route := "/" + rand.Text() + "/clip.mp4"
	s := http.Server{Handler: handler(peer, route, f), ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 40 * time.Second}
	time.AfterFunc(5*time.Minute, func() { s.Close() })
	fmt.Printf("http://%s%s\n", l.Addr(), route)
	if err = s.Serve(l); err != http.ErrServerClosed {
		log.Fatal("fixture server stopped unexpectedly")
	}
}
