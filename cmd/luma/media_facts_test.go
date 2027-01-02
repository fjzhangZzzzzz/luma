package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeFacts(t *testing.T) {
	const frame = "#media_type 0: video\n#dimensions 0: 1920x1080\n#media_type 1: subtitle\n"
	const output = "Output #0, framecrc, to 'pipe:1':\n"
	const sub = "  Stream #0:1(chi): Subtitle: subrip\n"
	for _, v := range []struct {
		text string
		want bool
	}{
		{output + sub, true}, {sub + output, false}, {output + strings.Replace(sub, "chi", "eng", 1), false}, {output + strings.Replace(sub, "0:1", "0:2", 1), false},
	} {
		f, ok := parseMediaFacts(frame, v.text)
		if !ok || f.Width != 1920 || f.Height != 1080 || f.Subtitles != 1 || f.ChineseTag != v.want {
			t.Fatal(f)
		}
	}
	if _, ok := parseMediaFacts("", output+sub); ok {
		t.Fatal("缺少画面尺寸")
	}
	var log probeLog
	log.Write(make([]byte, 100000))
	if len(log) != 64<<10 {
		t.Fatal("诊断未限长")
	}
}
func TestProbeFactsRequiresLocalReview(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/media-facts/one", nil)
	probeFacts(w, r, func(http.ResponseWriter, *http.Request) { t.Fatal("不得读取媒体") }, "")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
