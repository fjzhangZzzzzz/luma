package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"path"
	"sort"
	"strings"
	"time"
)

// 只关联本轮公开查询中同时出现的同一资源。名称和近似容量均不能建立关联。
func sharedRecords(raw []byte, code string, rows []busRow) ([]indexRecord, error) {
	var doc struct {
		Items []indexRecord `xml:"channel>item"`
	}
	if xml.Unmarshal(raw, &doc) != nil {
		return nil, errDiscovery
	}
	keys := map[string]bool{}
	for _, r := range rows {
		h := magnetHash(r.Link)
		if h == "" {
			continue
		}
		if feedCode.MatchString(r.Title) {
			item, ok := syndicationCandidate(r.Title, candidateFeatures{})
			if !ok || item.Code != code {
				continue
			}
		}
		keys[h] = true
	}
	var out []indexRecord
	for _, r := range doc.Items {
		h := strings.ToLower(r.Hash)
		if !keys[h] || !publicMetaURL.MatchString(r.Link) {
			continue
		}
		item, ok := syndicationCandidate(r.Title, candidateFeatures{})
		if !ok || item.Code != code {
			continue
		}
		delete(keys, h)
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, _ := syndicationCandidate(out[i].Title, candidateFeatures{})
		b, _ := syndicationCandidate(out[j].Title, candidateFeatures{})
		return a.Height > b.Height
	})
	return out, nil
}
func crossCheckBus(ctx context.Context, db *sql.DB, code string, rows []busRow) error {
	if !publicCode.MatchString(code) {
		return errCandidate
	}
	var matches []indexRecord
	e := fetchValidatedDocument(ctx, publicRSS+code, []string{"application/rss+xml", "application/xml", "text/xml"}, func(raw []byte) error {
		var err error
		matches, err = sharedRecords(raw, code, rows)
		return err
	}, true)
	if e != nil {
		return e
	}
	for _, r := range matches[:min(3, len(matches))] {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		e = fetchValidatedDocument(ctx, r.Link, []string{"application/x-bittorrent"}, func(raw []byte) error {
			v, err := inspectIndexFiles(raw, r.Hash, code)
			if err != nil {
				return err
			}
			if err := storeBusEvidence(db, code, r.Title, v, r.Hash); err != nil {
				return err
			}
			if collect, ok := ctx.Value(offerKey{}).(func(delivery)); ok {
				if preview, ok := packagePreview(code, r.Hash, v); ok {
					for _, f := range preview.files {
						collect(f)
					}
				}
			}
			return nil
		}, true)
		if e != nil {
			return e
		}
	}
	return nil
}
func storeBusEvidence(db *sql.DB, code, title string, v fileEvidence, hash string) error {
	item, ok := syndicationCandidate(title, candidateFeatures{})
	if !ok || item.Code != code || v.packageSize <= 0 {
		return errDiscovery
	}
	source := "JAVBus + Sukebei · 单文件"
	if v.directory {
		source = "JAVBus + Sukebei · 目录包"
	}
	if _, ok := packagePreview(code, hash, v); ok {
		source += " · 清单可解析，待核画质与字幕"
	}
	_, err := db.Exec(`INSERT OR IGNORE INTO temp.index_hints(code,height,subtitles,package_bytes,approx,source,checked,videos,video_bytes,captions)
 VALUES(?,?,?,?,'',?,unixepoch(),?,?,?)`, code, item.Height, subtitleHint(title), v.packageSize, source, v.Videos, v.VideoBytes, v.Captions)
	return err
}

// 复用正式清单解析。未核实的画质保留为 0，草案不登记为可派发来源。
func packagePreview(code, hash string, v fileEvidence) (*receiver, bool) {
	hash = strings.ToLower(hash)
	if !infoHashPattern.MatchString(hash) || v.unsupported || v.Videos != 1 || v.VideoBytes <= 0 || v.packageSize < v.VideoBytes || !video(v.filename) {
		return nil, false
	}
	item, ok := syndicationCandidate(v.filename, candidateFeatures{})
	if !ok || item.Code != code {
		return nil, false
	}
	entry := map[string]any{"target": code + strings.ToLower(path.Ext(v.filename)), "magnet": "magnet:?xt=urn:btih:" + hash, "deliveredName": v.filename, "bytes": v.packageSize, "height": 0, "subtitles": false}
	if v.directory {
		entry["deliveredFolder"] = v.folder
		entry["videoBytes"] = v.VideoBytes
	} else if v.packageSize != v.VideoBytes {
		return nil, false
	}
	data, e := json.Marshal([]any{entry})
	if e != nil {
		return nil, false
	}
	x, e := decodeReceiver(bytes.NewReader(data), &receiver{cloud: &previewSource{}}, 1)
	return x, e == nil
}
