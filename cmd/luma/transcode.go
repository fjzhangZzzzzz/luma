package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// Never pass the media URL, client headers, proxy environment, or a source
// filename to the child. Only container demuxers may read the loopback stream.
func mediaCommand(ctx context.Context, binary, source string, options ...string) *exec.Cmd {
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "http,tcp",
		"-format_whitelist", "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,rm",
		"-threads", "2", "-filter_threads", "2", "-i", source}
	cmd := exec.CommandContext(ctx, binary, append(args, options...)...)
	cmd.Env = []string{}
	return cmd
}

func compatibleCommand(ctx context.Context, binary, source string, startMS int64, audio string) *exec.Cmd {
	mapping := "0:a:0?"
	if audio != "" {
		mapping = "0:a:" + audio
	}
	cmd := mediaCommand(ctx, binary, source,
		"-map", "0:V:0", "-map", mapping, "-map_metadata", "-1", "-map_chapters", "-1", "-sn", "-dn",
		"-vf", "scale=w='min(iw,1280)':h='min(ih,720)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=fast_bilinear",
		"-c:v", "libx264", "-threads", "2", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:gte(t,n_forced*1)",
		"-c:a", "aac", "-ac", "2", "-b:a", "160k",
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-frag_duration", "250000", "-flush_packets", "1", "-f", "mp4", "pipe:1")
	if startMS > 0 {
		for i, arg := range cmd.Args {
			if arg == "-i" {
				cmd.Args = slices.Insert(cmd.Args, i, "-ss", strconv.FormatInt(startMS, 10)+"ms")
				break
			}
		}
	}
	return cmd
}

// Do not let upstream redirects or cookies reach FFmpeg.
type startupTiming struct {
	prefix    prefixStats
	started   time.Time
	firstByte atomic.Int64
	requests  atomic.Int64
}

func (s *startupTiming) header() string {
	return fmt.Sprintf("source;dur=%d, mux;dur=%d, reads;desc=\"%d\"", s.firstByte.Load()/int64(time.Millisecond), time.Since(s.started).Milliseconds(), s.requests.Load()) + s.prefix.header()
}

type sourceWriter struct {
	timing *startupTiming
	http.ResponseWriter
	header http.Header
	status int
}

func (w *sourceWriter) Header() http.Header { return w.header }
func (w *sourceWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if status != 200 && status != 206 && status != 416 {
		w.ResponseWriter.WriteHeader(502)
		return
	}
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if s := w.header.Get(k); s != "" {
			w.ResponseWriter.Header().Set(k, s)
		}
	}
	w.ResponseWriter.Header().Set("Content-Type", "application/octet-stream")
	w.ResponseWriter.WriteHeader(status)
}
func (w *sourceWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(200)
	}
	if w.status != 200 && w.status != 206 {
		return len(b), nil
	}
	if w.timing != nil && len(b) > 0 {
		w.timing.firstByte.CompareAndSwap(0, time.Since(w.timing.started).Nanoseconds())
	}
	return w.ResponseWriter.Write(b)
}

func loopbackMedia(ctx context.Context, open http.HandlerFunc, timing *startupTiming) (string, func(), error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return "", nil, e
	}
	host := l.Addr().String()
	route := "/" + rand.Text()
	session, cancel := context.WithCancel(ctx)
	prefix := &startupPrefix{ctx: session, timing: timing}
	srv := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return context.WithValue(session, prefixKey{}, prefix) },
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != host || r.RequestURI != route || (r.Method != "GET" && r.Method != "HEAD") {
				http.NotFound(w, r)
				return
			}
			clean, _ := http.NewRequestWithContext(r.Context(), r.Method, "/media", nil)
			if rg := r.Header.Get("Range"); rg != "" {
				clean.Header.Set("Range", rg)
			}
			if timing != nil {
				timing.requests.Add(1)
			}
			open(&sourceWriter{ResponseWriter: w, header: make(http.Header), timing: timing}, clean)
		}),
	}
	go srv.Serve(l)
	return "http://" + host + route, func() { cancel(); srv.Close(); prefix.close() }, nil
}

func registerTranscode(mux *http.ServeMux, items []item, ffmpeg string) {
	if !filepath.IsAbs(ffmpeg) || filepath.VolumeName(ffmpeg) != "" && len(filepath.VolumeName(ffmpeg)) > 2 {
		return
	}
	sources := transcodeSources(items)
	registerCompatible(mux, sources, func(ctx context.Context, source string, ms int64, audio string) *exec.Cmd {
		return compatibleCommand(ctx, ffmpeg, source, ms, audio)
	})
	registerAudioTracks(mux, sources, func(ctx context.Context, source string) *exec.Cmd {
		return mediaCommand(ctx, ffmpeg, source, "-map", "0:a", "-t", "0", "-c", "copy", "-f", "framecrc", "pipe:1")
	})
}

// Let one seek wait briefly for the previous process to exit. Serialize
// admission so later requests cannot jump ahead or form an unbounded queue.
type transcodeGate struct {
	active  chan struct{}
	waiting chan struct{}
}

func newTranscodeGate() *transcodeGate {
	return &transcodeGate{active: make(chan struct{}, 1), waiting: make(chan struct{}, 1)}
}

func (g *transcodeGate) acquire(ctx context.Context) bool {
	select {
	case g.waiting <- struct{}{}:
		defer func() { <-g.waiting }()
	default:
		return false
	}
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	case g.active <- struct{}{}:
		if ctx.Err() != nil {
			g.release()
			return false
		}
		return true
	}
}

func (g *transcodeGate) release() { <-g.active }

// Rebuilding the library replaces handlers while existing streams can
// still be playing. Both generations must share the same FFmpeg limit.
var compatibilityGate = newTranscodeGate()

func transcodeSources(items []item) map[string]http.HandlerFunc {
	sources := map[string]http.HandlerFunc{}
	for _, v := range items {
		if v.open != nil {
			sources[v.ID] = v.open
		}
	}
	return sources
}
func registerCompatible(mux *http.ServeMux, sources map[string]http.HandlerFunc, command func(context.Context, string, int64, string) *exec.Cmd) {
	gate := compatibilityGate
	mux.HandleFunc("GET /api/v1/compatible/{id}", func(w http.ResponseWriter, r *http.Request) {
		var startMS int64
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		audio := query.Get("audio")
		if values, ok := query["audio"]; ok {
			n, e := strconv.Atoi(audio)
			if len(values) != 1 || e != nil || n < 0 || n >= maxAudioTracks || strconv.Itoa(n) != audio {
				w.WriteHeader(400)
				return
			}
			if !privateReview(r) {
				w.WriteHeader(403)
				return
			}
		}
		if values, ok := query["startMs"]; ok {
			if len(values) != 1 {
				w.WriteHeader(400)
				return
			}
			ms, e := strconv.ParseInt(values[0], 10, 64)
			if e != nil || ms < 0 || ms > 604800000 || strconv.FormatInt(ms, 10) != values[0] {
				w.WriteHeader(400)
				return
			}
			startMS = ms
		}
		open := sources[r.PathValue("id")]
		if open == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Accept-Ranges", "none")
		if r.Method == "HEAD" {
			w.Header().Set("Content-Type", "video/mp4")
			return
		}
		if !gate.acquire(r.Context()) {
			if r.Context().Err() == nil {
				w.WriteHeader(http.StatusTooManyRequests)
			}
			return
		}
		defer gate.release()
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Hour)
		defer cancel()
		timing := &startupTiming{started: time.Now()}
		source, closeSource, e := loopbackMedia(ctx, open, timing)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		defer closeSource()
		cmd := command(ctx, source, startMS, audio)
		out, e := cmd.StdoutPipe()
		if e != nil || cmd.Start() != nil {
			w.WriteHeader(502)
			return
		}
		var buf [32 * 1024]byte
		n, err := out.Read(buf[:])
		if n == 0 || err != nil {
			cancel()
			cmd.Wait()
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Server-Timing", timing.header())
		// Flush small startup fragments too, even when they do not fill the HTTP buffer.
		controller := http.NewResponseController(w)
		for sent := 0; ; {
			if _, err = w.Write(buf[:n]); err != nil {
				break
			}
			_ = controller.Flush()
			sent += n
			if sent >= len(buf) {
				_, err = io.CopyBuffer(w, out, buf[:])
				break
			}
			n, err = out.Read(buf[:])
			if n == 0 {
				if err == io.EOF {
					err = nil
				}
				break
			}
		}
		if err != nil {
			cancel()
		}
		cmd.Wait()
	})
}
