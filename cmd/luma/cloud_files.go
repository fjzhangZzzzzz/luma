package main

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

type cloudFile struct {
	Name string
	Size int64
	Dir  bool
}
type cloudMove struct {
	From, To string
	Size     int64
}

var cloudNumberedPart = regexp.MustCompile("^[-._ ][0-9]+$")
var cloudPart = regexp.MustCompile("(?i)(^|[^a-z0-9])(cd|disc|disk|part|pt)[ ._-]*[0-9]+([^a-z0-9]|$)")
var cloudLanguage = regexp.MustCompile("(?i)[.](zh|zh-cn|zh-tw|zh-hans|zh-hant|chs|cht|chi|zho|en|eng|ja|jpn|ko|kor|简体|繁体)$")

// 只按回执规划单层目录。清理候选仍需入库验证和独立确认。
func planCloudFiles(code, original, target string, videoBytes, total int64, entries []cloudFile) (moves []cloudMove, trash []cloudFile, held []cloudFile, err error) {
	ext := path.Ext(original)
	stem := strings.TrimSuffix(original, ext)
	if code == "" || planCode(code) != code || !video(original) || !video(target) || strings.TrimSuffix(target, path.Ext(target)) != code || !strings.EqualFold(ext, path.Ext(target)) || videoBytes <= 0 || total < videoBytes || total > 1<<53-1 {
		return nil, nil, nil, errors.New("正片回执或目标名称无效")
	}
	if cloudPart.MatchString(stem) || cloudNumberedPart.MatchString(strings.TrimPrefix(strings.ToUpper(stem), code)) {
		return nil, nil, nil, errors.New("疑似分段正片，需人工核对")
	}
	if feedCode.MatchString(stem) {
		v, ok := syndicationCandidate(stem, candidateFeatures{})
		if !ok || v.Code != code {
			return nil, nil, nil, errors.New("正片番号不一致")
		}
	}
	seen := map[string]bool{}
	destinations := map[string]bool{}
	var found bool
	var clips int64
	moves = []cloudMove{{original, target, videoBytes}}
	for _, f := range entries {
		key := strings.ToLower(f.Name)
		if f.Dir || !validRemoteSegment(f.Name) || seen[key] || f.Size < 0 || f.Size > total {
			return nil, nil, nil, errors.New("交付目录含异常条目、重名或大小不符")
		}
		seen[key] = true
		total -= f.Size
		if f.Name == original {
			found = f.Size == videoBytes
			continue
		}
		if promotionalClip(f.Name, f.Size) {
			clips += f.Size
			trash = append(trash, f)
			continue
		}
		suffix := path.Ext(f.Name)
		base := strings.TrimSuffix(f.Name, suffix)
		switch strings.ToLower(suffix) {
		case ".mp4", ".mkv", ".avi", ".mov", ".ts", ".m2ts", ".wmv", ".webm", ".m4v", ".mpg", ".mpeg", ".flv", ".rm", ".rmvb", ".vob", ".m2v", ".mts", ".iso":
			return nil, nil, nil, errors.New("发现其他视频，需核对正片或分段")
		case ".srt", ".ass", ".ssa", ".vtt", ".sub":
			lang := ""
			if !strings.EqualFold(base, stem) && !strings.EqualFold(base, code) {
				lang = cloudLanguage.FindString(base)
				base = strings.TrimSuffix(base, lang)
			}
			if f.Size > 0 && (strings.EqualFold(base, stem) || strings.EqualFold(base, code)) {
				to := code + lang + suffix
				dest := strings.ToLower(to)
				if destinations[dest] {
					return nil, nil, nil, errors.New("字幕改名后重名")
				}
				destinations[dest] = true
				moves = append(moves, cloudMove{f.Name, to, f.Size})
				continue
			}
		case ".url", ".txt":
			switch strings.ToLower(base) {
			case "推广网址", "广告网址", "推广", "广告", "promo", "promotion":
				if f.Size > 0 {
					trash = append(trash, f)
					continue
				}
			}
		}
		held = append(held, f)
	}
	if !found || total != 0 || clips > videoBytes/20 {
		return nil, nil, nil, errors.New("正片、整包大小或样片占比不符")
	}
	if len(held) > 0 {
		trash = nil
	}
	return moves, trash, held, nil
}
