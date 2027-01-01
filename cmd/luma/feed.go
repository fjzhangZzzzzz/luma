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
	var inputs []queueInput
	for dec.More() {
		var in queueInput
		if len(inputs) >= 10000 || dec.Decode(&in) != nil {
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
	seen := make(map[queueInput]bool)
	for _, in := range inputs {
		if seen[in] {
			continue
		}
		seen[in] = true
		id, e := insertCandidate(tx, in)
		if e == sql.ErrNoRows {
			continue
		}
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'import','pending',?)", id, time.Now().UnixMilli()); e != nil {
			return e
		}
	}
	return tx.Commit()
}
