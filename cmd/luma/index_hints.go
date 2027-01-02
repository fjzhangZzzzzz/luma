package main

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"
)

const hintsDDL = `CREATE TEMP TABLE IF NOT EXISTS index_hints(code TEXT,height INTEGER,subtitles INTEGER,package_bytes INTEGER,approx TEXT,source TEXT,PRIMARY KEY(code,height,subtitles,package_bytes,approx,source))`
const publicRSS = "https://sukebei.nyaa.si/?page=rss&c=2_2&q="

var packageLabel = regexp.MustCompile(`^[0-9]{1,6}(?:[.][0-9]{1,3})? [KMGT]iB$`)
var publicCode = regexp.MustCompile(`^[A-Z]{2,12}-[0-9]{3,5}$`)

// 索引描述整包，不作为交付清单。不保存地址、标题、哈希或链接。
type indexHint struct {
	Approx    string `json:"approx,omitempty"`
	Source    string `json:"source,omitempty"`
	Height    int    `json:"height,omitempty"`
	Subtitles bool   `json:"subtitleHint,omitempty"`
	Bytes     int64  `json:"packageBytes,omitempty"`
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
		sub := strings.Contains(v.Title, "中文字幕") && !strings.Contains(v.Title, "无中文字幕") && !strings.Contains(v.Title, "無中文字幕")
		_, writeErr = tx.Exec("INSERT OR IGNORE INTO temp.index_hints VALUES(?,?,?,?,?,?)", v.Code, v.Height, sub, n, approx, source)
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
	rows, err := tx.Query("SELECT code,height,subtitles,package_bytes,approx,source FROM temp.index_hints ORDER BY code,height DESC,subtitles DESC,package_bytes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]indexHint{}
	for rows.Next() {
		var code string
		var h indexHint
		if err = rows.Scan(&code, &h.Height, &h.Subtitles, &h.Bytes, &h.Approx, &h.Source); err != nil {
			return nil, err
		}
		if len(out[code]) < 8 {
			out[code] = append(out[code], h)
		}
	}
	return out, rows.Err()
}

// 只使用本轮发行方网页提供的编号，不从本地收藏、偏好或数据库构造查询。
func refreshPublicHints(ctx context.Context, db *sql.DB, codes []string) error {
	if _, err := db.Exec(hintsDDL + `;DELETE FROM temp.index_hints WHERE source='Sukebei'`); err != nil {
		return errDiscovery
	}
	var last error
	for i, code := range codes {
		if i >= 3 {
			break
		}
		if !publicCode.MatchString(code) {
			continue
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
		err := fetchValidatedDocument(ctx, publicRSS+code, []string{"application/rss+xml", "application/xml", "text/xml"}, func(data []byte) error {
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				return e
			}
			defer tx.Rollback()
			if e = storeIndexHints(tx, data, code); e != nil {
				return e
			}
			return tx.Commit()
		}, true)
		if err != nil {
			if err == discoveryIssue("restricted") || err == discoveryIssue("limited") {
				return err
			}
			last = err
		}
	}
	return last
}
