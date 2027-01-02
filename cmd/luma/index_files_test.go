package main

import (
	"crypto/sha1"
	"fmt"
	"github.com/trim21/go-bencode"
	"strings"
	"testing"
)

func TestIndexFileEvidence(t *testing.T) {
	for _, test := range []struct {
		names  []string
		videos int
		size   int64
		subs   int
	}{
		{[]string{"DEMO-123.mkv", "DEMO-123.srt"}, 1, 4294967296, 1},
		{[]string{"DEMO-123.mkv", "sample.mp4"}, 2, 0, 0},
		{[]string{"DEMO-123.mkv", "other.rmvb"}, 2, 0, 0},
		{[]string{"DEMO-456.mp4"}, 1, 0, 0},
		{[]string{"DEMO-123.mp4"}, 1, 4294967296, 0},
	} {
		info := map[string]any{"name": test.names[0], "length": int64(4294967296)}
		if len(test.names) > 1 {
			var files []map[string]any
			for _, name := range test.names {
				files = append(files, map[string]any{"length": int64(4294967296), "path": []string{name}})
			}
			info = map[string]any{"name": "folder", "files": files}
		}
		raw, err := bencode.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		hash := fmt.Sprintf("%x", sha1.Sum(raw))
		data := append(append([]byte("d4:info"), raw...), 'e')
		v, err := inspectIndexFiles(data, hash, "DEMO-123")
		if err != nil || v.Videos != test.videos || v.Captions != test.subs || v.VideoBytes != test.size {
			t.Fatal(v, err)
		}
		if _, err = inspectIndexFiles(data, strings.Repeat("0", 40), "DEMO-123"); err == nil {
			t.Fatal("未拒绝标识冲突")
		}
	}
	for _, bad := range []string{"http://sukebei.nyaa.si/download/1.torrent", "https://sukebei.nyaa.si/download/1.torrent?key=2", "https://sukebei.nyaa.si.invalid/download/1.torrent"} {
		if publicMetaURL.MatchString(bad) {
			t.Fatal("不应访问非固定来源")
		}
	}
}
