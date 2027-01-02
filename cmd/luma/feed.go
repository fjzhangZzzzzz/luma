package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var errFeed = errors.New("invalid or unreadable local candidate feed")

func importFeeds(db *sql.DB, root string, rules ...ratingRule) error {
	return importDocuments(db, root, false, rules...)
}
func importCharts(db *sql.DB, root string) error {
	return importDocuments(db, root, true)
}
func importDocuments(db *sql.DB, root string, charts bool, rules ...ratingRule) error {
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() {
		return errFeed
	}
	dir, e := os.OpenRoot(root)
	if e != nil {
		return errFeed
	}
	defer dir.Close()
	files, e := fs.ReadDir(dir.FS(), ".")
	if e != nil {
		return errFeed
	}
	if e = initQueue(db); e != nil {
		return e
	}
	var failed bool
	for _, f := range files {
		ext := strings.ToLower(path.Ext(f.Name()))
		if strings.HasPrefix(f.Name(), ".") || (charts && ext != ".html" && ext != ".htm") || (!charts && ext != ".json") {
			continue
		}
		if charts {
			if !f.Type().IsRegular() {
				failed = true
				continue
			}
			data, err := listingJSON(sidecar(dir, f.Name(), maxDiscoveryBytes))
			if err != nil || importFeed(db, data) != nil {
				failed = true
			}
			continue
		}
		if !f.Type().IsRegular() {
			return errFeed
		}
		if e = importFeed(db, sidecar(dir, f.Name(), 4<<20), rules...); e != nil {
			return e
		}
	}
	if failed {
		return errFeed
	}
	return nil
}

type candidateRating struct {
	Source string  `json:"source"`
	Score  float64 `json:"score"`
	Votes  *int    `json:"votes,omitempty"`
}

type candidateRatings []candidateRating

var ratingSource = regexp.MustCompile(`^[\p{L}\p{Nd}][\p{L}\p{Nd}._-]{0,31}$`)

// 必填评分可以为零。投票数未知时省略该字段，
// 以区别于明确报告的零票。
func (ratings *candidateRatings) UnmarshalJSON(data []byte) error {
	var entries []struct {
		Source string          `json:"source"`
		Score  *float64        `json:"score"`
		Votes  json.RawMessage `json:"votes"`
		Max    json.RawMessage `json:"max"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&entries) != nil || entries == nil || len(entries) > 8 {
		return errCandidate
	}
	result := make(candidateRatings, 0, len(entries))
	for _, e := range entries {
		if !ratingSource.MatchString(e.Source) || e.Score == nil || *e.Score < 0 || *e.Score > 10 {
			return errCandidate
		}
		for _, r := range result {
			if strings.EqualFold(r.Source, e.Source) {
				return errCandidate
			}
		}
		r := candidateRating{Source: e.Source, Score: *e.Score}
		if e.Max != nil {
			var scale int
			if json.Unmarshal(e.Max, &scale) != nil || (scale != 5 && scale != 10) || r.Score > float64(scale) {
				return errCandidate
			}
			if scale == 5 {
				r.Score *= 2
			}
		}
		if e.Votes != nil && (json.Unmarshal(e.Votes, &r.Votes) != nil || r.Votes == nil || *r.Votes < 0 || *r.Votes > 2147483647) {
			return errCandidate
		}
		result = append(result, r)
	}
	*ratings = result
	return nil
}

// 可选依据仅保留在本地。顾问只读取原有队列字段，
// 导入的元数据不能批准条目或修改已有投票。
type candidateFeatures struct {
	Ratings candidateRatings `json:"ratings,omitempty"`
	Actors  []string         `json:"actors,omitempty"`
	Genres  []string         `json:"genres,omitempty"`
	Plot    string           `json:"plot,omitempty"`
}

// 独立于候选输入，避免订阅方伪造已有资料依据。
type featureEvidence struct {
	Source string `json:"source"`
	candidateFeatures
}
type storedFeatures struct {
	PublisherSource string `json:"publisherSource,omitempty"`
	PublisherTitle  string `json:"publisherTitle,omitempty"`
	candidateFeatures
	Evidence  []featureEvidence `json:"evidence,omitempty"`
	Truncated bool              `json:"evidenceTruncated,omitempty"`
}

func (f *storedFeatures) record(source string, v candidateFeatures) bool {
	for _, seen := range f.Evidence {
		if seen.Source == source && reflect.DeepEqual(seen.candidateFeatures, v) {
			return false
		}
	}
	if len(f.Evidence) >= 8 {
		if f.Truncated {
			return false
		}
		f.Truncated = true
		return true
	}
	f.Evidence = append(f.Evidence, featureEvidence{Source: source, candidateFeatures: v})
	return true
}

type feedCandidate struct {
	MetadataSource string `json:"metadataSource,omitempty"`
	queueInput
	candidateFeatures
}

func (v candidateFeatures) valid() bool {
	text := func(s string, max int) bool {
		return len(s) <= max && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.Contains(s, "://") && !strings.Contains(strings.ToLower(s), "magnet:")
	}
	if !text(v.Plot, 4096) {
		return false
	}
	for _, names := range [][]string{v.Actors, v.Genres} {
		if len(names) > 32 {
			return false
		}
		for _, name := range names {
			if strings.TrimSpace(name) == "" || !text(name, 128) {
				return false
			}
		}
	}
	return true
}

func importFeed(db *sql.DB, data []byte, rules ...ratingRule) error {
	if !utf8.Valid(data) {
		return errFeed
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	token, e := dec.Token()
	if e != nil || token != json.Delim('[') {
		return errFeed
	}
	var inputs []feedCandidate
	for dec.More() {
		var in feedCandidate
		if len(inputs) >= 10000 || dec.Decode(&in) != nil || !in.candidateFeatures.valid() || (in.MetadataSource != "" && !ratingSource.MatchString(in.MetadataSource)) {
			return errFeed
		}
		inputs = append(inputs, in)
	}
	token, e = dec.Token()
	if e != nil || token != json.Delim(']') || dec.Decode(new(any)) != io.EOF {
		return errFeed
	}
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, in := range inputs {
		if len(rules) > 0 {
			in.Qualified = false
		}
		id, e := insertCandidate(tx, in.queueInput)
		if e != nil && e != sql.ErrNoRows {
			return e
		}
		if e == nil {
			if _, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'import','pending',?)", id, time.Now().UnixMilli()); e != nil {
				return e
			}
		}
		if e == sql.ErrNoRows {
			code := queueSeparator.ReplaceAllString(strings.ToUpper(strings.TrimSpace(in.Code)), "-")
			title := strings.TrimSpace(in.Title)
			if title != "" && !strings.EqualFold(title, code) {
				if _, e = tx.Exec(`UPDATE candidates SET title=? WHERE code=? AND status='pending' AND (title='' OR title=code COLLATE NOCASE)`, title, code); e != nil {
					return e
				}
			}
		}
		if e = saveSourcedFeatures(tx, in.Code, in.candidateFeatures, in.MetadataSource, rules...); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// 从多个来源逐字段补齐缺失信息。只有新存入的评分来源才能触发资格判定规则。
// 不得改写已审核的条目。
func saveCandidateFeatures(tx *sql.Tx, code string, v candidateFeatures, rules ...ratingRule) error {
	return saveSourcedFeatures(tx, code, v, "", rules...)
}

func saveSourcedFeatures(tx *sql.Tx, code string, v candidateFeatures, source string, rules ...ratingRule) error {
	if len(v.Actors)+len(v.Genres)+len(v.Plot)+len(v.Ratings) == 0 {
		return nil
	}
	code = queueSeparator.ReplaceAllString(strings.ToUpper(strings.TrimSpace(code)), "-")
	var id int64
	var raw string
	err := tx.QueryRow(`SELECT c.id,coalesce(f.features,'{}') FROM candidates c
 LEFT JOIN candidate_features f ON f.candidate=c.id WHERE c.code=? AND c.status='pending'`, code).Scan(&id, &raw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var current storedFeatures
	if err = json.Unmarshal([]byte(raw), &current); err != nil {
		return err
	}
	if len(current.Evidence) == 0 && raw != "{}" {
		// 旧库没有提供方信息，不能把新到的来源倒推为历史来源。
		current.record("", current.candidateFeatures)
	}
	changed := current.record(source, v)
	if len(current.Actors) == 0 && len(v.Actors) > 0 {
		current.Actors = v.Actors
		changed = true
	}
	if len(current.Genres) == 0 && len(v.Genres) > 0 {
		current.Genres = v.Genres
		changed = true
	}
	if current.Plot == "" && v.Plot != "" {
		current.Plot = v.Plot
		changed = true
	}
	var added candidateRatings
next:
	for _, rating := range v.Ratings {
		for i, prev := range current.Ratings {
			if strings.EqualFold(prev.Source, rating.Source) {
				// 仅当评分与已存分数完全一致时才补充依据。零是已知分数。
				if prev.Score == rating.Score && prev.Votes == nil && rating.Votes != nil {
					current.Ratings[i].Votes = rating.Votes
					added = append(added, current.Ratings[i])
				}
				continue next
			}
		}
		if len(current.Ratings) >= 8 {
			continue
		}
		current.Ratings = append(current.Ratings, rating)
		added = append(added, rating)
	}
	if !changed && len(added) == 0 {
		return nil
	}
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO candidate_features(candidate,features) VALUES(?,?)
 ON CONFLICT(candidate) DO UPDATE SET features=excluded.features`, id, string(data)); err != nil {
		return err
	}
	if len(added) == 0 || len(rules) == 0 {
		return nil
	}
	return qualifyRating(tx, code, added, rules)
}
