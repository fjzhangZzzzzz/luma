package main

import (
	"database/sql"
	"errors"
	"os"
)

// Read files before starting the write transaction. A review completed
// during filesystem I/O takes precedence when saveCandidateFeatures runs.
func importCandidateNFO(db *sql.DB, root string, rules ...ratingRule) error {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return errFeed
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return errFeed
	}
	defer dir.Close()
	if err = initQueue(db); err != nil {
		return err
	}
	rows, err := db.Query("SELECT code FROM candidates WHERE status='pending' ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err = rows.Scan(&code); err != nil {
			return err
		}
		if code != "" && planCode(code) == code {
			codes = append(codes, code)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var inputs []feedCandidate
	total := 0
	for _, code := range codes {
		name := code + ".nfo"
		st, e := dir.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !st.Mode().IsRegular() || st.Size() > maxCandidateNFOBytes {
			return errFeed
		}
		data := sidecar(dir, name, maxCandidateNFOBytes)
		total += len(data)
		if total > 32<<20 {
			return errFeed
		}
		f, e := parseCandidateNFO(data)
		if e != nil {
			return errFeed
		}
		inputs = append(inputs, feedCandidate{queueInput: queueInput{Code: code}, candidateFeatures: f})
	}
	if len(inputs) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, in := range inputs {
		if err = saveCandidateFeatures(tx, in.Code, in.candidateFeatures, rules...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
