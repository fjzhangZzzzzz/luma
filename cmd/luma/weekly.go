package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

// 复用 javdbapi 的匿名摘要输出，固定一页，不请求评论、详情或会话。
func refreshWeekly(parent context.Context, db *sql.DB, bin string, lookup, enrich bool) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "ranking", "--period", "weekly", "--type", "censored", "--max-pages", "1", "--output", "console", "--summary-only")
	cmd.Env = publicCommandEnv()
	data, e := cmd.Output()
	if e != nil {
		return "", discoveryIssue("unavailable")
	}
	return saveWeekly(db, data, lookup, enrich)
}
func importWeekly(db *sql.DB, data []byte) (string, error) { return saveWeekly(db, data, false, false) }
func saveWeekly(db *sql.DB, data []byte, lookup, enrich bool) (string, error) {
	if len(data) > 2<<20 {
		return "", errCandidate
	}
	var items []feedCandidate
	seen := map[string]bool{}
	var best string
	var score float64
	var votes int
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		var v struct {
			Code, Title string
			Score       *struct {
				Value float64
				Count int
			}
		}
		if json.Unmarshal(line, &v) != nil || len(items) >= 100 {
			return "", errCandidate
		}
		code := strings.ToUpper(strings.TrimSpace(v.Code))
		if seen[code] || !publicCode.MatchString(code) || v.Score == nil || v.Score.Count <= 0 || v.Score.Count > 2147483647 || v.Score.Value <= 0 || v.Score.Value > 5 {
			continue
		}
		fields := map[string]*strings.Builder{"id": {}, "title": {}}
		fields["id"].WriteString(code)
		fields["title"].WriteString(v.Title)
		item, ok := (listingCard{fields: fields}).candidate()
		if !ok {
			continue
		}
		seen[code] = true
		item.MetadataSource = "JavDB"
		item.Ratings = candidateRatings{{Source: "JavDB", Score: v.Score.Value * 2, Votes: &v.Score.Count}}
		items = append(items, item)
		if v.Score.Value > score || v.Score.Value == score && v.Score.Count > votes {
			best = code
			score = v.Score.Value
			votes = v.Score.Count
		}
	}
	if len(items) == 0 {
		return "", errCandidate
	}
	raw, e := json.Marshal(items)
	if e != nil || initQueue(db) != nil || importFeed(db, raw) != nil {
		return "", errCandidate
	}
	tx, e := db.Begin()
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("CREATE TEMP TABLE IF NOT EXISTS weekly_public(code TEXT PRIMARY KEY,score REAL,votes INTEGER,lookup INTEGER,enrich INTEGER,checked INTEGER);DELETE FROM temp.weekly_public"); e != nil {
		return "", e
	}
	for _, item := range items {
		r := item.Ratings[0]
		if _, e = tx.Exec("INSERT INTO temp.weekly_public VALUES(?,?,?,?,?,unixepoch())", item.Code, r.Score, *r.Votes, lookup, enrich); e != nil {
			return "", e
		}
	}
	if e = tx.Commit(); e != nil {
		return "", e
	}
	return best, nil
}
