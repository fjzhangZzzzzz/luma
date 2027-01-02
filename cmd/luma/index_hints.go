package main

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"
)

const hintsDDL = `CREATE TEMP TABLE IF NOT EXISTS index_hints(code TEXT,height INTEGER,subtitles INTEGER,package_bytes INTEGER,approx TEXT,source TEXT,checked INTEGER,videos INTEGER DEFAULT 0,video_bytes INTEGER DEFAULT 0,captions INTEGER DEFAULT 0,PRIMARY KEY(code,height,subtitles,package_bytes,approx,source))`
const publicRSS = "https://sukebei.nyaa.si/?page=rss&c=2_2&q="

var packageLabel = regexp.MustCompile(`^[0-9]{1,6}(?:[.][0-9]{1,3})? [KMGT]iB$`)
var publicCode = regexp.MustCompile(`^[A-Z]{2,12}-[0-9]{3,5}$`)

// 索引描述整包，不作为交付清单。不保存地址、标题、哈希或链接。
type indexHint struct {
	fileEvidence
	Checked   int64  `json:"checked,omitempty"`
	Approx    string `json:"approx,omitempty"`
	Source    string `json:"source,omitempty"`
	Height    int    `json:"height,omitempty"`
	Subtitles bool   `json:"subtitleHint,omitempty"`
	Bytes     int64  `json:"packageBytes,omitempty"`
}

func subtitleHint(title string) bool {
	return strings.Contains(title, "中文字幕") && !strings.Contains(title, "无中文字幕") && !strings.Contains(title, "無中文字幕")
}

func readIndexHints(tx *sql.Tx, data []byte) error {
	return storeIndexHints(tx, data, "")
}
func storeIndexHints(tx *sql.Tx, data []byte, code string) error {
	var writeErr error
	source := ""
	if code != "" {
		source = "Sukebei"
	}
	_, err := parseSyndication(data, func(v feedCandidate, n int64, approx string) {
		if code != "" && v.Code != code {
			return
		}
		if writeErr != nil {
			return
		}
		sub := subtitleHint(v.Title)
		_, writeErr = tx.Exec("INSERT OR IGNORE INTO temp.index_hints(code,height,subtitles,package_bytes,approx,source,checked) VALUES(?,?,?,?,?,?,CASE WHEN ?='' THEN 0 ELSE unixepoch() END)", v.Code, v.Height, sub, n, approx, source, source)
	})
	if err != nil || writeErr != nil {
		return errFeed
	}
	return nil
}

func readHints(tx *sql.Tx) (map[string][]indexHint, error) {
	var present bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_temp_master WHERE type='table' AND name='index_hints')").Scan(&present); err != nil || !present {
		return nil, err
	}
	rows, err := tx.Query("SELECT code,height,subtitles,package_bytes,approx,source,checked,videos,video_bytes,captions FROM temp.index_hints WHERE source='' OR checked>unixepoch()-604800 ORDER BY code,video_bytes>0 DESC,videos>0 DESC,height DESC,subtitles DESC,package_bytes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]indexHint{}
	for rows.Next() {
		var code string
		var h indexHint
		if err = rows.Scan(&code, &h.Height, &h.Subtitles, &h.Bytes, &h.Approx, &h.Source, &h.Checked, &h.Videos, &h.VideoBytes, &h.Captions); err != nil {
			return nil, err
		}
		if len(out[code]) < 8 {
			out[code] = append(out[code], h)
		}
	}
	return out, rows.Err()
}

// 只使用本轮发行方网页提供的编号，不从本地收藏、偏好或数据库构造查询。
// 组合查询可能截断。只替换实际命中的编号，未命中只登记首次空样本，不刷新旧证据的有效期。
func saveHintGroup(tx *sql.Tx, data []byte, codes []string, matched map[string]bool, probe string, record indexRecord, files fileEvidence) error {
	for _, code := range codes {
		if !matched[code] && len(codes) > 1 {
			if _, err := tx.Exec("INSERT INTO public_samples(code,checked,hints) VALUES(?,unixepoch(),'[]') ON CONFLICT(code) DO UPDATE SET checked=excluded.checked WHERE hints='[]'", code); err != nil {
				return err
			}
			continue
		}
		// 未重新核对文件清单时，不丢弃或续期已有的文件证据。
		if len(codes) > 1 && (code != probe || files.Videos == 0) {
			var verified bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM public_samples p,json_each(p.hints) j WHERE p.code=? AND j.value->>4>0)", code).Scan(&verified); err != nil {
				return err
			}
			if verified {
				continue
			}
		}
		var r indexRecord
		var f fileEvidence
		if code == probe {
			r, f = record, files
		}
		if err := savePublicSample(tx, data, code, r, f); err != nil {
			return err
		}
	}
	return nil
}

func refreshPublicHints(ctx context.Context, db *sql.DB, groups [][]string) error {
	if _, err := db.Exec("DELETE FROM public_samples WHERE checked<=unixepoch()-604800"); err != nil {
		return errDiscovery
	}
	var last error
	for i, codes := range groups {
		if i >= 3 {
			break
		}
		if len(codes) == 0 || len(codes) > 6 || slices.ContainsFunc(codes, func(c string) bool { return !publicCode.MatchString(c) }) {
			continue
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
		var sampleErr error
		err := fetchValidatedDocument(ctx, publicRSS+strings.Join(codes, "%7C"), []string{"application/rss+xml", "application/xml", "text/xml"}, func(data []byte) error {
			matched := map[string]bool{}
			if _, e := parseSyndication(data, func(v feedCandidate, _ int64, _ string) { matched[v.Code] = true }); e != nil {
				return e
			}
			probe := ""
			for _, c := range codes {
				if matched[c] {
					probe = c
					break
				}
			}
			record, files, probeErr := indexFileSample(ctx, data, probe)
			sampleErr = probeErr
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				return e
			}
			defer tx.Rollback()
			if e = saveHintGroup(tx, data, codes, matched, probe, record, files); e != nil {
				return e
			}
			return tx.Commit()
		}, true)
		if err == nil || sampleErr == discoveryIssue("restricted") || sampleErr == discoveryIssue("limited") {
			err = sampleErr
		}
		if err != nil {
			if err == discoveryIssue("restricted") || err == discoveryIssue("limited") {
				return err
			}
			last = err
		}
	}
	return last
}

// 持久化的只有公开编号、抓取时间和去重标注。未开启公开索引时不加载。
func restorePublicSamples(db *sql.DB) error {
	_, err := db.Exec(hintsDDL + `;
 CREATE TABLE IF NOT EXISTS public_samples(code TEXT PRIMARY KEY,checked INTEGER NOT NULL,hints TEXT NOT NULL);
 CREATE TEMP VIEW IF NOT EXISTS empty_samples AS SELECT code,checked FROM main.public_samples WHERE checked>unixepoch()-604800 AND hints='[]';
 DELETE FROM public_samples WHERE checked<=unixepoch()-604800;
 INSERT OR IGNORE INTO temp.index_hints
 SELECT p.code,j.value->>0,j.value->>1,j.value->>2,j.value->>3,'Sukebei',p.checked,coalesce(j.value->>4,0),coalesce(j.value->>5,0),coalesce(j.value->>6,0)
 FROM public_samples p,json_each(p.hints) j`)
	return err
}

// 空结果只撤下同编号的旧标注。网络或解析错误保留上次成功记录至过期。
func replacePublicSample(tx *sql.Tx, data []byte, code string) error {
	return savePublicSample(tx, data, code, indexRecord{}, fileEvidence{})
}
func savePublicSample(tx *sql.Tx, data []byte, code string, record indexRecord, files fileEvidence) error {
	if !publicCode.MatchString(code) {
		return errDiscovery
	}
	if _, err := tx.Exec("DELETE FROM temp.index_hints WHERE source='Sukebei' AND code=?", code); err != nil {
		return err
	}
	if err := storeIndexHints(tx, data, code); err != nil {
		return err
	}
	if files.Videos > 0 {
		v, ok := syndicationCandidate(record.Title, candidateFeatures{})
		if !ok || v.Code != code {
			return errDiscovery
		}
		if _, err := tx.Exec(`UPDATE temp.index_hints SET videos=?,video_bytes=?,captions=? WHERE source='Sukebei' AND code=? AND height=? AND approx=? AND subtitles=?`, files.Videos, files.VideoBytes, files.Captions, code, v.Height, record.Approx, subtitleHint(v.Title)); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO public_samples(code,checked,hints)
 SELECT ?,unixepoch(),json_group_array(json_array(height,subtitles,package_bytes,approx,videos,video_bytes,captions)) FROM
 (SELECT * FROM temp.index_hints WHERE code=? AND source='Sukebei' ORDER BY height DESC,subtitles DESC,package_bytes,approx LIMIT 8)`, code, code)
	return err
}

// 只在本轮网页卡片中轮选，空结果也记入轮换，避免启动时总查第一页首项。
func pickSample(cards []feedCandidate, checked map[string]int64, selected []string) string {
	var choice string
	for _, card := range cards {
		code := card.Code
		if !publicCode.MatchString(code) || slices.Contains(selected, code) {
			continue
		}
		if choice == "" || checked[code] < checked[choice] {
			choice = code
		}
	}
	return choice
}

func publicChecks(db *sql.DB) (map[string]int64, error) {
	rows, err := db.Query("SELECT code,checked FROM public_samples")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var code string
		var at int64
		if err = rows.Scan(&code, &at); err != nil {
			return nil, err
		}
		out[code] = at
	}
	return out, rows.Err()
}

// 只有本次运行启用了公开抽样才读取未命中记录。过期与未查均不推断为无资源。
func emptySampleTimes(tx *sql.Tx) (map[string]int64, error) {
	var enabled bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_temp_master WHERE type='view' AND name='empty_samples')").Scan(&enabled); err != nil || !enabled {
		return nil, err
	}
	rows, err := tx.Query("SELECT code,checked FROM temp.empty_samples")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var code string
		var checked int64
		if err = rows.Scan(&code, &checked); err != nil {
			return nil, err
		}
		out[code] = checked
	}
	return out, rows.Err()
}
