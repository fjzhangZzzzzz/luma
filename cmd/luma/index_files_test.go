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
		if v.packageSize != int64(len(test.names))*4294967296 || v.directory != (len(test.names) > 1) || err != nil || v.Videos != test.videos || v.Captions != test.subs || v.VideoBytes != test.size {
			t.Fatal(v, err)
		}
		draft, ok := packagePreview("DEMO-123", hash, v)
		if ok != (test.size > 0) {
			t.Fatal("清单与正片证据不一致")
		}
		if ok {
			if len(draft.versions) != 1 || draft.versions[0].Height != 0 || draft.writeToken != "" {
				t.Fatal("未核验版本不能派发")
			}
			for _, f := range draft.files {
				if f.Bytes != v.packageSize || f.filename != test.names[0] || v.directory && (f.videoBytes != test.size || f.folder != "folder") {
					t.Fatal("目录包映射错误")
				}
			}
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

func TestSharedRecords(t *testing.T) {
	hash := strings.Repeat("ab", 20)
	row := busRow{Title: "TEST-123", Link: "magnet:?xt=urn:btih:" + hash}
	doc := `<rss xmlns:nyaa="https://sukebei.nyaa.si/xmlns/nyaa"><channel><item><title>TEST-123 1080p</title><link>https://sukebei.nyaa.si/download/123.torrent</link><nyaa:infoHash>` + hash + `</nyaa:infoHash></item></channel></rss>`
	for i, data := range []string{doc, strings.Replace(doc, hash, strings.Repeat("cd", 20), 1), strings.Replace(doc, "TEST-123", "TEST-456", 1), strings.Replace(doc, ".si/", ".si.invalid/", 2)} {
		entries, e := sharedRecords([]byte(data), "TEST-123", []busRow{row})
		if e != nil || (len(entries) == 1) != (i == 0) {
			t.Fatal(i, e)
		}
	}
}

func TestPackageWithShortClip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		bytes int64
		ok    bool
	}{
		{"sample.mp4", 10 << 20, true}, {"广告.mp4", 5 << 20, true}, {"other.mp4", 2 << 20, false}, {"sample.mp4", 60 << 20, false}, {"DEMO-123-CD2.mp4", 1 << 20, false},
	} {
		files := []map[string]any{{"length": tc.bytes, "path": []string{tc.name}}, {"length": int64(1 << 30), "path": []string{"DEMO-123.mp4"}}, {"length": 100, "path": []string{"DEMO-123.zh.srt"}}}
		raw, e := bencode.Marshal(map[string]any{"name": "folder", "files": files})
		if e != nil {
			t.Fatal(e)
		}
		hash := fmt.Sprintf("%x", sha1.Sum(raw))
		v, e := inspectIndexFiles(append(append([]byte("d4:info"), raw...), 'e'), hash, "DEMO-123")
		_, ok := packagePreview("DEMO-123", hash, v)
		if e != nil || ok != tc.ok || v.Videos != 2 || v.Captions != 1 || v.packageSize != (1<<30)+tc.bytes+100 {
			t.Fatal(tc, e, v)
		}
	}
}
