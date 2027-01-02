package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/trim21/go-bencode"
)

// 仅处理固定站点的公开元数据，不访问清单中的任何地址，也不保留文件名。
var publicMetaURL = regexp.MustCompile(`^https://sukebei[.]nyaa[.]si/download/[0-9]{1,12}[.]torrent$`)

type indexRecord struct {
	Title  string `xml:"title"`
	Link   string `xml:"link"`
	Hash   string `xml:"https://sukebei.nyaa.si/xmlns/nyaa infoHash"`
	Approx string `xml:"https://sukebei.nyaa.si/xmlns/nyaa size"`
}
type fileEvidence struct {
	packageSize      int64
	folder, filename string
	unsupported      bool
	directory        bool
	Videos           int   `json:"videos,omitempty"`
	VideoBytes       int64 `json:"videoBytes,omitempty"`
	Captions         int   `json:"captions,omitempty"`
}

func inspectIndexFiles(data []byte, hash, code string) (fileEvidence, error) {
	var empty fileEvidence
	var meta struct {
		Info bencode.RawBytes `bencode:"info"`
	}
	if len(data) > maxDiscoveryBytes || bencode.Unmarshal(data, &meta) != nil || len(meta.Info) == 0 {
		return empty, errDiscovery
	}
	// BitTorrent v1 以原始 info 字典的摘要标识条目。
	sum := sha1.Sum(meta.Info)
	if !strings.EqualFold(hash, hex.EncodeToString(sum[:])) {
		return empty, errDiscovery
	}
	type member struct {
		Length int64    `bencode:"length"`
		Path   []string `bencode:"path"`
	}
	var info struct {
		Name   string   `bencode:"name"`
		Length int64    `bencode:"length"`
		Files  []member `bencode:"files"`
	}
	if bencode.Unmarshal(meta.Info, &info) != nil || len(info.Files) > 4096 || info.Name == "" {
		return empty, errDiscovery
	}
	if info.Files == nil {
		info.Files = []member{{info.Length, []string{info.Name}}}
	} else if info.Length != 0 {
		return empty, errDiscovery
	}
	var result fileEvidence
	result.directory = info.Length == 0
	if result.directory {
		result.folder = info.Name
	}
	seen := map[string]bool{}
	var extras int64
	var clips int
	for _, f := range info.Files {
		if len(f.Path) == 0 || f.Length < 0 || f.Length > 1<<53-1 {
			return empty, errDiscovery
		}
		if f.Length > (1<<53-1)-result.packageSize {
			return empty, errDiscovery
		}
		result.packageSize += f.Length
		name := f.Path[len(f.Path)-1]
		key := strings.ToLower(name)
		if len(f.Path) != 1 || !validRemoteSegment(name) || seen[key] || (!video(name) && !packageAttachment(name)) {
			result.unsupported = true
		}
		seen[key] = true
		switch strings.ToLower(path.Ext(name)) {
		case ".srt", ".ass", ".ssa", ".vtt", ".sub":
			result.Captions++
		case ".mkv", ".mp4", ".avi", ".mov", ".ts", ".m2ts", ".wmv", ".webm", ".m4v", ".mpg", ".mpeg", ".flv", ".rm", ".rmvb", ".vob", ".m2v", ".mts":
			result.Videos++
			if promotionalClip(name, f.Length) {
				clips++
				extras += f.Length
				continue
			}
			v, ok := syndicationCandidate(name, candidateFeatures{})
			if ok && v.Code == code && !strings.ContainsAny(name, "/\\:") {
				result.VideoBytes = f.Length
				result.filename = name
			}
		}
	}
	if result.Videos-clips != 1 || extras > result.VideoBytes/20 {
		result.VideoBytes = 0
	}
	return result, nil
}

func indexFileSample(ctx context.Context, data []byte, code string) (indexRecord, fileEvidence, error) {
	var doc struct {
		Items []indexRecord `xml:"channel>item"`
	}
	var chosen indexRecord
	var evidence fileEvidence
	if xml.Unmarshal(data, &doc) != nil {
		return chosen, evidence, errDiscovery
	}
	best := -1
	for _, r := range doc.Items {
		v, ok := syndicationCandidate(r.Title, candidateFeatures{})
		if !ok || v.Code != code || !publicMetaURL.MatchString(r.Link) || !infoHashPattern.MatchString(strings.ToLower(r.Hash)) || !packageLabel.MatchString(r.Approx) {
			continue
		}
		if v.Height > best {
			chosen = r
			best = v.Height
		}
	}
	if best < 0 {
		return chosen, evidence, nil
	}
	select {
	case <-ctx.Done():
		return chosen, evidence, ctx.Err()
	case <-time.After(3 * time.Second):
	}
	err := fetchValidatedDocument(ctx, chosen.Link, []string{"application/x-bittorrent"}, func(raw []byte) error {
		var e error
		evidence, e = inspectIndexFiles(raw, chosen.Hash, code)
		return e
	}, true)
	return chosen, evidence, err
}
