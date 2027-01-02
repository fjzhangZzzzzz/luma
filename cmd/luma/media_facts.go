package main

import (
	"context"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// 限制临时诊断缓冲区，只提取输出流中与 framecrc 一致的语言标记。
type probeLog []byte

func (b *probeLog) Write(p []byte) (int, error) {
	n := min(len(p), (64<<10)-len(*b))
	*b = append(*b, p[:n]...)
	return len(p), nil
}

type mediaFacts struct {
	Width      int  `json:"width"`
	Height     int  `json:"height"`
	Subtitles  int  `json:"subtitles"`
	ChineseTag bool `json:"chineseTag"`
}

var dimensions = regexp.MustCompile(`(?m)^#dimensions 0: +([0-9]{1,5})x([0-9]{1,5})?$`)
var taggedSubtitle = regexp.MustCompile(`(?im)^  Stream #0:([0-9]{1,2})\((chi|zho|zh|cmn|zh-hans|zh-hant|zh-cn|zh-tw)\): Subtitle: `)

func parseMediaFacts(data, diagnostics string) (mediaFacts, bool) {
	var out mediaFacts
	match := dimensions.FindStringSubmatch(data)
	if match == nil {
		return out, false
	}
	out.Width, _ = strconv.Atoi(match[1])
	out.Height, _ = strconv.Atoi(match[2])
	tracks := map[string]bool{}
	for line := range strings.SplitSeq(data, "\n") {
		m := audioField.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if m != nil && m[1] == "media_type" && m[3] == "subtitle" {
			tracks[m[2]] = true
		}
	}
	out.Subtitles = len(tracks)
	if _, output, ok := strings.Cut(diagnostics, "Output #0, framecrc, to 'pipe:1':"); ok {
		for _, m := range taggedSubtitle.FindAllStringSubmatch(output, -1) {
			if tracks[m[1]] {
				out.ChineseTag = true
			}
		}
	}
	return out, out.Width > 0 && out.Height > 0
}

func probeFacts(w http.ResponseWriter, r *http.Request, open http.HandlerFunc, binary string) {
	w.Header().Set("Cache-Control", "no-store")
	if !privateReview(r) || r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery || open == nil {
		w.WriteHeader(404)
		return
	}
	probeStreams(w, r, open, func(ctx context.Context, source string) *exec.Cmd {
		cmd := mediaCommand(ctx, binary, source, "-map", "0:V:0", "-map", "0:s?", "-t", "0", "-c", "copy", "-f", "framecrc", "pipe:1")
		for i, arg := range cmd.Args {
			if arg == "-loglevel" {
				cmd.Args[i+1] = "info"
				break
			}
		}
		return cmd
	}, true)
}
