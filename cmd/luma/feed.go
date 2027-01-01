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
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var errFeed = errors.New("invalid or unreadable local candidate feed")

func importFeeds(db *sql.DB, root string) error {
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
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".") || !strings.EqualFold(path.Ext(f.Name()), ".json") {
			continue
		}
		if !f.Type().IsRegular() {
			return errFeed
		}
		if e = importFeed(db, sidecar(dir, f.Name(), 4<<20)); e != nil {
			return e
		}
	}
	return nil
}

// Optional evidence stays local. The advisor only reads the original queue
// fields; imported metadata cannot approve an item or change an existing vote.
type candidateFeatures struct {
	Actors []string `json:"actors,omitempty"`
	Genres []string `json:"genres,omitempty"`
	Plot   string   `json:"plot,omitempty"`
}
type feedCandidate struct {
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

func importFeed(db *sql.DB, data []byte) error {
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
		if len(inputs) >= 10000 || dec.Decode(&in) != nil || !in.candidateFeatures.valid() {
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
		id, e := insertCandidate(tx, in.queueInput)
		if e != nil && e != sql.ErrNoRows {
			return e
		}
		if e == nil {
			if _, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'import','pending',?)", id, time.Now().UnixMilli()); e != nil {
				return e
			}
		}
		if e = saveCandidateFeatures(tx, in.Code, in.candidateFeatures); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// Older pending entries can be enriched once. A repeated import cannot
// replace existing evidence or modify a reviewed candidate.
func saveCandidateFeatures(tx *sql.Tx, code string, v candidateFeatures) error {
	if len(v.Actors)+len(v.Genres)+len(v.Plot) == 0 {
		return nil
	}
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	code = queueSeparator.ReplaceAllString(strings.ToUpper(strings.TrimSpace(code)), "-")
	_, e = tx.Exec("INSERT INTO candidate_features(candidate,features) SELECT id,? FROM candidates WHERE code=? AND status='pending' ON CONFLICT(candidate) DO NOTHING", string(raw), code)
	return e
}
