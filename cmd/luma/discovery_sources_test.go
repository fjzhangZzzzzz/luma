package main

import (
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDiscoverySourcesRecovery(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var recovered atomic.Bool
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/rss+xml")
		items := "<item><title>TEST-123</title></item>"
		if r.URL.Path == "/first" {
			if !recovered.Load() {
				w.WriteHeader(403)
				return
			}
			items += "<item><title>TEST-456</title></item>"
		}
		io.WriteString(w, `<rss version="2.0"><channel><title>Feed</title>`+items+"</channel></rss>")
	}))
	defer server.Close()
	var sources discoverySources
	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.Var(&sources, "discover-xml", "")
	if err := flags.Parse([]string{"-discover-xml", server.URL + "/first", "-discover-xml", server.URL + "/second", "-discover-xml", server.URL + "/second"}); err != nil {
		t.Fatal(err)
	}
	if !sources.valid() || len(sources) != 2 || sources.String() != "" {
		t.Fatal("来源配置异常")
	}
	refresh := func() []string {
		return sources.refresh("syndication", func(u string) error { return discoverSyndication(t.Context(), db, u) })
	}
	if f := refresh(); len(f) != 1 || f[0] != "syndication#1:restricted" {
		t.Fatal(f)
	}
	res, err := db.Exec("UPDATE candidates SET status='archived' WHERE code='TEST-123'")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatal("备用来源未入队")
	}
	recovered.Store(true)
	for i := 0; i < 2; i++ {
		if f := refresh(); len(f) > 0 {
			t.Fatal(f)
		}
	}
	var total, kept, fresh int
	if err := db.QueryRow("SELECT count(*),sum(code='TEST-123' AND status='archived'),sum(code='TEST-456' AND status='pending') FROM candidates").Scan(&total, &kept, &fresh); err != nil {
		t.Fatal(err)
	}
	if total != 2 || kept != 1 || fresh != 1 || calls.Load() != 6 {
		t.Fatal(total, kept, fresh, calls.Load())
	}
	if (discoverySources{server.URL, "http://example.org/unsafe"}).valid() {
		t.Fatal("未校验后续来源")
	}
}
