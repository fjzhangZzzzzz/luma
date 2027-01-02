package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxAudioTracks = 32

var audioProbeGate = newTranscodeGate()

type audioTrack struct {
	Index  int    `json:"index"`
	Codec  string `json:"codec"`
	Layout string `json:"layout,omitempty"`
}

// 仅接受程序生成的 framecrc 字段，忽略输入标签和诊断信息。
var audioField = regexp.MustCompile(`^#(media_type|codec_id|channel_layout_name) +([0-9]{1,2}): +([A-Za-z0-9_.()+-]{1,40})$`)

func parseAudioTracks(data string) []audioTrack {
	var tracks [maxAudioTracks]audioTrack
	var audio [maxAudioTracks]bool
	for line := range strings.SplitSeq(data, "\n") {
		m := audioField.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if m == nil {
			continue
		}
		i, _ := strconv.Atoi(m[2])
		if i >= maxAudioTracks {
			continue
		}
		switch m[1] {
		case "media_type":
			audio[i] = m[3] == "audio"
		case "codec_id":
			tracks[i].Codec = m[3]
		case "channel_layout_name":
			tracks[i].Layout = m[3]
		}
	}
	var result []audioTrack
	for i, t := range tracks {
		if audio[i] && t.Codec != "" {
			t.Index = i
			result = append(result, t)
		}
	}
	return result
}

func registerAudioTracks(mux *http.ServeMux, sources map[string]http.HandlerFunc, command func(context.Context, string) *exec.Cmd) {
	mux.HandleFunc("GET /api/v1/audio-tracks/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		open := sources[r.PathValue("id")]
		if !privateReview(r) || r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery || open == nil {
			w.WriteHeader(404)
			return
		}
		probeStreams(w, r, open, command, false)
	})
}
func probeStreams(w http.ResponseWriter, r *http.Request, open http.HandlerFunc, command func(context.Context, string) *exec.Cmd, facts bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if !audioProbeGate.acquire(ctx) {
		w.WriteHeader(429)
		return
	}
	defer audioProbeGate.release()
	source, stop, err := loopbackMedia(ctx, open, nil)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	defer stop()
	cmd := command(ctx, source)
	var diagnostics probeLog
	if facts {
		cmd.Stderr = &diagnostics
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		w.WriteHeader(502)
		return
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(out, limit+1))
	if err != nil || len(data) > limit {
		cancel()
	}
	if cmd.Wait() != nil || ctx.Err() != nil {
		w.WriteHeader(502)
		return
	}
	if facts {
		v, ok := parseMediaFacts(string(data), string(diagnostics))
		if !ok {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
		return
	}
	tracks := parseAudioTracks(string(data))
	if len(tracks) == 0 {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(tracks)
}
