package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestTranscodeChild(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	r, e := http.NewRequest("GET", os.Args[len(os.Args)-1], nil)
	if e != nil {
		os.Exit(1)
	}
	r.Header.Set("Range", "bytes=1-3")
	res, e := http.DefaultClient.Do(r)
	if e != nil || res.StatusCode != 206 {
		os.Exit(2)
	}
	io.Copy(os.Stdout, res.Body)
	res.Body.Close()
	os.Exit(0)
}

func TestTranscode(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	mux := http.NewServeMux()
	registerCompatible(mux, []item{
		{ID: "meta"},
		{ID: "ok", open: func(w http.ResponseWriter, r *http.Request) {
			if len(r.Header) != 1 || r.Header.Get("Range") != "bytes=1-3" {
				t.Error("unsafe source request")
			}
			http.ServeContent(w, r, "sample.mp4", time.Time{}, strings.NewReader("01234"))
		}},
		{ID: "wait", open: func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			close(canceled)
		}},
	}, func(ctx context.Context, source string) *exec.Cmd {
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTranscodeChild$", "--", source)
	})
	do := func(ctx context.Context, id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/compatible/"+id+"?secret=private", nil)
		req.Header.Set("Authorization", "secret")
		mux.ServeHTTP(w, req)
		return w
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if do(ctx, "meta").Code != 404 || do(ctx, "unknown").Code != 404 {
		t.Fatal("missing source")
	}
	done := make(chan struct{})
	go func() { defer close(done); do(ctx, "wait") }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no source")
	}
	if do(ctx, "ok").Code != 429 {
		t.Fatal("missing concurrency limit")
	}
	cancel()
	for _, c := range []chan struct{}{done, canceled} {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("did not cancel")
		}
	}
	w := do(context.Background(), "ok")
	if w.Code != 200 || w.Body.String() != "123" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("bad stream %d", w.Code)
	}
}

func TestTranscodeSource(t *testing.T) {
	source, stop, e := loopbackMedia(context.Background(), func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.invalid/secret", 302)
	})
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	for _, tc := range []struct {
		method, suffix, host string
		code                 int
	}{
		{"GET", "", "", 502}, {"GET", "?a=1", "", 404}, {"GET", "/x", "", 404}, {"GET", "", "example.invalid", 404}, {"POST", "", "", 404},
	} {
		r, _ := http.NewRequest(tc.method, source+tc.suffix, nil)
		if tc.host != "" {
			r.Host = tc.host
		}
		res, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.code || res.Header.Get("Location") != "" || bytes.Contains(b, []byte("secret")) {
			t.Fatal("unsafe response")
		}
	}
	cmd := compatibleCommand(context.Background(), "ffmpeg", source)
	args := strings.Join(cmd.Args, " ")
	if cmd.Env == nil || len(cmd.Env) != 0 || !strings.Contains(args, "-protocol_whitelist http,tcp -format_whitelist ") || strings.Contains(args, "hls") || strings.Contains(args, "concat") {
		t.Fatal("unsafe child")
	}
}

func TestTranscodeReal(t *testing.T) {
	binary := os.Getenv("LUMA_TEST_FFMPEG")
	if binary == "" {
		t.Skip("set LUMA_TEST_FFMPEG to an absolute path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-nostdin", "-f", "lavfi", "-i", "color=size=160x90:rate=10", "-f", "lavfi", "-i", "anullsrc", "-t", "1", "-c:v", "mpeg4", "-c:a", "aac", "-f", "matroska", "pipe:1")
	data, e := cmd.Output()
	if e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	registerTranscode(mux, []item{{ID: "test", open: func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "test.mkv", time.Time{}, bytes.NewReader(data))
	}}}, binary)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/compatible/test", nil))
	for _, atom := range []string{"ftyp", "moof", "mdat", "avc1", "mp4a"} {
		if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(atom)) {
			t.Fatalf("status %d, missing %s", w.Code, atom)
		}
	}
}

func TestTranscodeNoPlaylist(t *testing.T) {
	binary := os.Getenv("LUMA_TEST_FFMPEG")
	if binary == "" {
		t.Skip("set LUMA_TEST_FFMPEG to an absolute path")
	}
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("FFmpeg loaded a nested resource")
		w.WriteHeader(404)
	}))
	defer trap.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	playlist := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\n" + trap.URL + "/chunk.ts\n#EXT-X-ENDLIST\n"
	mux := http.NewServeMux()
	registerTranscode(mux, []item{{ID: "playlist", open: func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "movie.mp4", time.Time{}, strings.NewReader(playlist))
	}}}, binary)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/compatible/playlist", nil))
	if w.Code != 502 || w.Body.Len() != 0 || ctx.Err() != nil {
		t.Fatal("playlist not rejected safely")
	}
}
