package main

import (
	"reflect"
	"testing"
)

func TestPlanCloudFiles(t *testing.T) {
	main := cloudFile{"ABC-123 1080p.MKV", 100, false}
	sub := cloudFile{"ABC-123 1080p.zh-Hans.SRT", 2, false}
	other := cloudFile{"abc-123.ass", 1, false}
	sample := cloudFile{"sample.mp4", 5, false}
	ad := cloudFile{"推广网址.url", 1, false}
	files := []cloudFile{sub, sample, main, ad, other}
	moves, trash, held, err := planCloudFiles("ABC-123", main.Name, "ABC-123.MKV", 100, 109, files)
	want := []cloudMove{{main.Name, "ABC-123.MKV", 100}, {sub.Name, "ABC-123.zh-Hans.SRT", 2}, {other.Name, "ABC-123.ass", 1}}
	if err != nil || !reflect.DeepEqual(moves, want) || !reflect.DeepEqual(trash, []cloudFile{sample, ad}) || len(held) != 0 {
		t.Fatal(moves, trash, held, err)
	}
	for _, name := range []string{"网址.url", "poster.jpg", "unknown.srt", "ABC-123.private.srt", "未知.txt"} {
		extra := cloudFile{name, 1, false}
		moves, trash, held, err = planCloudFiles("ABC-123", main.Name, "ABC-123.MKV", 100, 110, append(files, extra))
		if err != nil || !reflect.DeepEqual(moves, want) || len(trash) != 0 || !reflect.DeepEqual(held, []cloudFile{extra}) {
			t.Fatal(name, moves, trash, held, err)
		}
	}
}

func TestPlanCloudFilesBlocked(t *testing.T) {
	main := cloudFile{"Original.mkv", 100, false}
	for _, v := range []struct {
		name     string
		original string
		total    int64
		files    []cloudFile
	}{
		{"缺正片", main.Name, 100, []cloudFile{{"x.jpg", 100, false}}},
		{"整包不符", main.Name, 101, []cloudFile{main}},
		{"正片大小", main.Name, 101, []cloudFile{{main.Name, 101, false}}},
		{"分段", "ABC-123-CD1.mkv", 100, []cloudFile{{"ABC-123-CD1.mkv", 100, false}}},
		{"编号分段", "ABC-123-1.mkv", 100, []cloudFile{{"ABC-123-1.mkv", 100, false}}},
		{"冲突番号", "ABC-124.mkv", 100, []cloudFile{{"ABC-124.mkv", 100, false}}},
		{"其他视频", main.Name, 101, []cloudFile{main, {"other.wmv", 1, false}}},
		{"样片过多", main.Name, 106, []cloudFile{main, {"sample.mp4", 3, false}, {"promo.mp4", 3, false}}},
		{"目录", main.Name, 100, []cloudFile{main, {"dir", 0, true}}},
		{"路径", main.Name, 101, []cloudFile{main, {"../x", 1, false}}},
		{"重名", main.Name, 101, []cloudFile{main, {"original.MKV", 1, false}}},
		{"字幕冲突", main.Name, 102, []cloudFile{main, {"Original.en.srt", 1, false}, {"ABC-123.EN.SRT", 1, false}}},
	} {
		t.Run(v.name, func(t *testing.T) {
			m, c, h, e := planCloudFiles("ABC-123", v.original, "ABC-123.mkv", 100, v.total, v.files)
			if e == nil || m != nil || c != nil || h != nil {
				t.Fatal(m, c, h, e)
			}
		})
	}
}
