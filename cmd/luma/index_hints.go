package main

import (
	"database/sql"
	"strings"
)

// 索引描述整包，不作为交付清单。不保存地址、标题、哈希或链接。
type indexHint struct {
	Height    int   `json:"height,omitempty"`
	Subtitles bool  `json:"subtitleHint,omitempty"`
	Bytes     int64 `json:"packageBytes,omitempty"`
}

func readIndexHints(tx *sql.Tx, data []byte) error {
	var writeErr error
	_, err := parseSyndication(data, func(v feedCandidate, n int64) {
		if writeErr != nil {
			return
		}
		sub := strings.Contains(v.Title, "中文字幕") && !strings.Contains(v.Title, "无中文字幕") && !strings.Contains(v.Title, "無中文字幕")
		_, writeErr = tx.Exec("INSERT OR IGNORE INTO temp.index_hints VALUES(?,?,?,?)", v.Code, v.Height, sub, n)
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
	rows, err := tx.Query("SELECT code,height,subtitles,package_bytes FROM temp.index_hints ORDER BY code,height DESC,subtitles DESC,package_bytes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]indexHint{}
	for rows.Next() {
		var code string
		var h indexHint
		if err = rows.Scan(&code, &h.Height, &h.Subtitles, &h.Bytes); err != nil {
			return nil, err
		}
		if len(out[code]) < 8 {
			out[code] = append(out[code], h)
		}
	}
	return out, rows.Err()
}
