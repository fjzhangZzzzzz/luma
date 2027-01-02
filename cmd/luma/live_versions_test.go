package main

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLiveVersions(t *testing.T) {
	const first = `{"code":"TEST-1","sourceId":"remote_1","ext":"mkv","height":2160,"subtitles":true,"bytes":4294967296}`
	const second = `{"code":"TEST-1","sourceId":"remote_1","ext":"mkv","height":1080,"subtitles":false}`
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RawQuery != "" || r.ContentLength != 0 || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Accept") != "application/json" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unexpected inventory request")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.URL.Path {
		case "/slow":
			close(entered)
			<-r.Context().Done()
		case "/first":
			io.WriteString(w, "["+first+"]")
		case "/second":
			io.WriteString(w, "["+second+"]")
		case "/conflict":
			io.WriteString(w, "["+first+","+strings.Replace(first, "4294967296", "2", 1)+"]")
		case "/zero":
			io.WriteString(w, "["+strings.Replace(first, "4294967296", "0", 1)+"]")
		case "/empty":
			io.WriteString(w, "[]")
		case "/redirect":
			http.Redirect(w, r, "/trap", 302)
		case "/invalid":
			io.WriteString(w, "["+first+`,{"code":"TEST-2","sourceId":"../private","height":1080,"ext":"mp4","subtitles":false}]`)
		case "/link":
			io.WriteString(w, `[{"code":"TEST-1","sourceId":"secret","ext":"mkv","height":1080,"subtitles":true,"url":"http://`+r.Host+`/trap"}]`)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "[]")
		case "/encoded":
			w.Header().Set("Content-Encoding", "gzip")
			io.WriteString(w, "[]")
		case "/large":
			w.(http.Flusher).Flush()
			io.WriteString(w, "[]"+strings.Repeat(" ", maxDiscoveryBytes))
		case "/unavailable":
			w.WriteHeader(503)
		default:
			t.Error("unexpected secondary inventory request")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	db, _ := setupDispatch(t, ":memory:", "")
	if _, err := db.Exec("UPDATE candidates SET status='approved' WHERE code='TEST-1'"); err != nil {
		t.Fatal(err)
	}
	plan := func() planEntry {
		t.Helper()
		p, e := readPlan(db)
		if e != nil || len(p) != 1 || p[0].ID != 1 || p[0].Code != "TEST-1" {
			t.Fatal("approval or identity changed", p, e)
		}
		return p[0]
	}
	fetch := func(route string) planEntry {
		t.Helper()
		if e := refreshVersions(t.Context(), db, srv.URL+route); e != nil {
			t.Fatal(route, e)
		}
		return plan()
	}
	blocked := func() {
		t.Helper()
		p := plan()
		if !p.Blocked || p.Target != "" || p.SourceID != "" {
			t.Fatal("stale version survived", p)
		}
	}
	for _, route := range []string{"/zero", "/conflict", "/empty", "/redirect", "/invalid", "/link", "/html", "/encoded", "/large", "/unavailable", "/first?token=secret", "/cancel"} {
		if p := fetch("/first"); p.Blocked || p.SourceID != "remote_1" || p.Height != 2160 || !p.Subtitles || p.Revision == "" {
			t.Fatal("initial version not ready", p)
		}
		var size int64
		if err := db.QueryRow("SELECT bytes FROM temp.plan_sizes WHERE source_id='remote_1'").Scan(&size); err != nil || size != 4294967296 {
			t.Fatal("未读取来源大小", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if route == "/cancel" {
			cancel()
		}
		e := refreshVersions(ctx, db, srv.URL+route)
		if err := db.QueryRow("SELECT count(*) FROM temp.plan_sizes").Scan(&size); err != nil || size != 0 {
			t.Fatal("旧大小未清除", err)
		}
		cancel()
		if route == "/empty" {
			if e != nil {
				t.Fatal("empty inventory rejected", e)
			}
		} else if e == nil || strings.Contains(e.Error(), srv.URL) || strings.Contains(e.Error(), "secret") || strings.Contains(e.Error(), "private") {
			t.Fatalf("expected sanitized failure for %s", route)
		}
		blocked()
	}
	// 服务商响应缓慢时，过期版本不能继续可用，也不能一直占用 SQLite 连接。
	fetch("/first")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- refreshVersions(ctx, db, srv.URL+"/slow") }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("refresh did not reach provider")
	}
	blocked()
	if ctx.Err() != nil {
		t.Fatal("refresh held database during network I/O")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled refresh succeeded")
	}
	blocked()
	old := fetch("/first")
	current := fetch("/second")
	if current.Blocked || current.Revision == "" || current.Revision == old.Revision || current.Height != 1080 || current.Subtitles || current.SourceID != old.SourceID || current.Target != old.Target {
		t.Fatal("refresh did not replace old plan", old, current)
	}
	req := dispatchRequest{ID: current.ID, Confirm: true, dispatchPayload: dispatchPayload{SourceID: current.SourceID, Target: current.Target}}
	for _, v := range []string{"", old.Revision} {
		req.Revision = v
		if status := reserveDispatch(db, req, rand.Text()); status != 409 {
			t.Fatal("missing or stale revision accepted", status)
		}
	}
	req.Revision = current.Revision
	if status := reserveDispatch(db, req, rand.Text()); status != 0 {
		t.Fatal("current version refused", status)
	}
}
