package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	registerCompatible(mux, transcodeSources([]item{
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
	}), func(ctx context.Context, source string, ms int64, audio string) *exec.Cmd {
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
	// Issue the replacement before the previous child has exited.
	stop := time.AfterFunc(50*time.Millisecond, cancel)
	defer stop.Stop()
	w := do(t.Context(), "ok")
	for _, c := range []chan struct{}{done, canceled} {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("did not cancel")
		}
	}
	if w.Code != 200 || w.Body.String() != "123" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("bad stream %d", w.Code)
	}
}

func TestTranscodeSource(t *testing.T) {
	source, stop, e := loopbackMedia(context.Background(), func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.invalid/secret", 302)
	}, nil)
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
	cmd := compatibleCommand(context.Background(), "ffmpeg", source, 12345, "")
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "-ss 12345ms -i "+source) || cmd.Env == nil || len(cmd.Env) != 0 || !strings.Contains(args, "-protocol_whitelist http,tcp -format_whitelist ") || strings.Contains(args, "hls") || strings.Contains(args, "concat") {
		t.Fatal("unsafe child")
	}
}

type firstFragmentWriter struct {
	*httptest.ResponseRecorder
	start time.Time
	first time.Duration
}

func (w *firstFragmentWriter) Write(b []byte) (int, error) {
	n, e := w.ResponseRecorder.Write(b)
	if w.first == 0 && bytes.Contains(w.Body.Bytes(), []byte("mdat")) {
		w.first = time.Since(w.start)
	}
	return n, e
}

func TestTranscodeReal(t *testing.T) {
	binary := os.Getenv("LUMA_TEST_FFMPEG")
	if binary == "" {
		t.Skip("set LUMA_TEST_FFMPEG to an absolute path")
	}
	for _, tc := range []struct{ input, want string }{{"160x90", "160x90"}, {"3840x2160", "1280x720"}, {"960x1280", "540x720"}} {
		t.Run(tc.input, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-nostdin", "-f", "lavfi", "-i", "color=size="+tc.input+":rate=24", "-f", "lavfi", "-i", "anullsrc", "-t", "1.5", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-c:a", "aac", "-f", "matroska", "pipe:1")
			data, e := cmd.Output()
			if e != nil {
				t.Fatal(e)
			}
			mux := http.NewServeMux()
			registerTranscode(mux, []item{{ID: "test", open: func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "test.mkv", time.Time{}, bytes.NewReader(data))
			}}}, binary)
			if tc.input == "160x90" {
				local := localInsights(mux)
				for _, check := range []struct {
					path   string
					status int
				}{
					{"audio-tracks/test", 200}, {"compatible/test?audio=0", 200}, {"compatible/test?audio=1", 502},
				} {
					r := httptest.NewRequestWithContext(ctx, "GET", "http://127.0.0.1:18096/api/v1/"+check.path, nil)
					r.RemoteAddr = "127.0.0.1:1234"
					result := httptest.NewRecorder()
					local.ServeHTTP(result, r)
					if result.Code != check.status || (check.path == "audio-tracks/test" && !strings.Contains(result.Body.String(), `"index":0,"codec":"aac"`)) {
						t.Fatalf("audio %s: %d", check.path, result.Code)
					}
				}
			}
			w := &firstFragmentWriter{ResponseRecorder: httptest.NewRecorder(), start: time.Now()}
			mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/api/v1/compatible/test", nil))
			if timing := w.Header().Get("Server-Timing"); !strings.Contains(timing, "source;dur=") || !strings.Contains(timing, "mux;dur=") || strings.Contains(timing, "http") {
				t.Fatal("invalid timing header")
			}
			t.Logf("first mdat %s, total %s, fragments %d", w.first, time.Since(w.start), bytes.Count(w.Body.Bytes(), []byte("moof")))
			for _, atom := range []string{"ftyp", "moof", "mdat", "avc1", "mp4a"} {
				if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(atom)) {
					t.Fatalf("status %d, missing %s", w.Code, atom)
				}
			}
			if w.first == 0 || bytes.Count(w.Body.Bytes(), []byte("moof")) < 4 {
				t.Fatal("expected short media fragments")
			}
			// Read packet timestamps with the same binary, without an ffprobe dependency.
			probe := exec.CommandContext(ctx, binary, "-v", "error", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-f", "framecrc", "pipe:1")
			probe.Stdin = bytes.NewReader(w.Body.Bytes())
			packets, e := probe.Output()
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Contains(packets, []byte("#dimensions 0: "+tc.want)) {
				t.Errorf("expected %s", tc.want)
			}
			var scale, first, end [2]float64
			for _, line := range strings.Split(string(packets), "\n") {
				var stream, num, den int
				if n, _ := fmt.Sscanf(line, "#tb %d: %d/%d", &stream, &num, &den); n == 3 {
					scale[stream] = float64(num) / float64(den)
					continue
				}
				fields := strings.Split(line, ",")
				if len(fields) < 4 || strings.HasPrefix(line, "#") {
					continue
				}
				parse := func(i int) int {
					n, err := strconv.Atoi(strings.TrimSpace(fields[i]))
					if err != nil {
						t.Fatal(err)
					}
					return n
				}
				stream = parse(0)
				if end[stream] == 0 {
					first[stream] = float64(parse(2)) * scale[stream]
				}
				end[stream] = float64(parse(2)+parse(3)) * scale[stream]
			}
			if end[0] < 1.4 || math.Abs(first[0]-first[1]) > 0.1 || math.Abs(end[0]-end[1]) > 0.1 {
				t.Fatalf("unexpected A/V timeline %v to %v", first, end)
			}
		})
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

func TestCompatibilityPosition(t *testing.T) {
	mux := http.NewServeMux()
	registerTranscode(mux, []item{{ID: "x", open: func(http.ResponseWriter, *http.Request) { t.Error("HEAD opened stream") }}}, filepath.Join(t.TempDir(), "ffmpeg"))
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"startMs=5000", 200}, {"startMs=0", 200}, {"startMs=604800001", 400}, {"startMs=-1", 400}, {"startMs=2&startMs=4", 400}, {"startMs=1.0", 400}, {"startMs=", 400},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("HEAD", "/api/v1/compatible/x?"+tc.query, nil))
		if w.Code != tc.want {
			t.Fatalf("%s: %d", tc.query, w.Code)
		}
	}
}

func TestTranscodeGate(t *testing.T) {
	for _, cancelWaiter := range []bool{false, true} {
		g := newTranscodeGate()
		if !g.acquire(t.Context()) {
			t.Fatal("first request refused")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan bool, 1)
		go func() { result <- g.acquire(ctx) }()
		deadline := time.Now().Add(time.Second)
		for len(g.waiting) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("seek did not wait")
			}
			time.Sleep(time.Millisecond)
		}
		if g.acquire(t.Context()) {
			t.Fatal("third request admitted")
		}
		if cancelWaiter {
			cancel()
		} else {
			g.release()
		}
		select {
		case ok := <-result:
			if ok == cancelWaiter {
				t.Fatal("unexpected seek admission", ok)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("seek failed to resume or cancel promptly")
		}
		g.release()
		if !g.acquire(t.Context()) {
			t.Fatal("slot leaked")
		}
		g.release()
	}
}

func TestAudioProbeChild(t *testing.T) {
	if os.Getenv("LUMA_TEST_AUDIO_CHILD") != "1" {
		return
	}
	fmt.Println("#media_type 0: audio\n#codec_id 0: aac\n#channel_layout_name 0: stereo\n#media_type 1: audio\n#codec_id 1: ac3\n#channel_layout_name 1: 5.1(side)\n#media_type 32: audio\n#codec_id 32: mp3\n#media_type 2: audio\n#codec_id 2: http://example.invalid\n#other 1: private")
	fmt.Fprintln(os.Stderr, "private")
	os.Exit(0)
}

func TestTranscodeAudio(t *testing.T) {
	mux := http.NewServeMux()
	sources := map[string]http.HandlerFunc{"ok": func(http.ResponseWriter, *http.Request) { t.Error("unexpected source request") }}
	registerAudioTracks(mux, sources, func(ctx context.Context, source string) *exec.Cmd {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 12*time.Second || !strings.HasPrefix(source, "http://127.0.0.1:") {
			t.Fatal("unsafe probe")
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAudioProbeChild$")
		cmd.Env = []string{"LUMA_TEST_AUDIO_CHILD=1"}
		return cmd
	})
	registerCompatible(mux, sources, func(ctx context.Context, source string, ms int64, audio string) *exec.Cmd {
		if audio != "31" || ms != 450 {
			t.Fatal("wrong track or offset")
		}
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	})
	local := localInsights(mux)
	request := func(h http.Handler, path, remote string, guest bool, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/"+path, nil)
		r.RemoteAddr = remote
		if guest {
			r = r.WithContext(context.WithValue(r.Context(), guestKey{}, guestAccess{Device: 1}))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || deviceRoute(r) {
			t.Fatalf("%s status %d", path, w.Code)
		}
		return strings.TrimSpace(w.Body.String())
	}
	const loop = "127.0.0.1:9999"
	const probe = "audio-tracks/ok"
	const selectTrack = "compatible/ok?audio=31&startMs=450"
	for _, path := range []string{probe, selectTrack} {
		denied := 404
		if path == selectTrack {
			denied = 403
		}
		request(mux, path, loop, false, denied)
		request(local, path, "192.0.2.1:99", false, denied)
		request(local, path, loop, true, denied)
	}
	request(local, probe+"?url=x", loop, false, 404)
	request(local, "audio-tracks/missing", loop, false, 404)
	for _, v := range []string{"", "-1", "32", "00", "01", "1.0", "1&audio=1", "1?", "%ZZ", "1;audio=2"} {
		request(local, "compatible/ok?audio="+v, loop, false, 400)
	}
	request(local, selectTrack, loop, false, 200)
	for _, a := range []string{"", "0", "31"} {
		cmd := compatibleCommand(t.Context(), "ffmpeg", "source", 0, a)
		want := "0:a:" + a
		if a == "" {
			want = "0:a:0?"
		}
		if !strings.Contains(strings.Join(cmd.Args, " "), " -map "+want+" -map_metadata ") {
			t.Fatal("unexpected track mapping")
		}
	}
	if !compatibilityGate.acquire(t.Context()) {
		t.Fatal("playback busy")
	}
	defer compatibilityGate.release()
	if got := request(local, probe, loop, false, 200); got != `[{"index":0,"codec":"aac","layout":"stereo"},{"index":1,"codec":"ac3","layout":"5.1(side)"}]` {
		t.Fatal("unexpected audio metadata")
	}
}
