package main

import (
	"database/sql"
	"path"
	"strings"
)

// Match the same complete filename stem used by the version planner. Keep
// queue codes and decisions private, including on paired device responses.
func recommendationExclusions(db *sql.DB, items []item) (map[string]bool, error) {
	if db == nil {
		return nil, nil
	}
	rows, e := db.Query("SELECT code FROM candidates WHERE status='archived'")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	codes := map[string]bool{}
	for rows.Next() {
		var code string
		if e = rows.Scan(&code); e != nil {
			return nil, e
		}
		codes[code] = true
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if len(codes) == 0 {
		return nil, nil
	}
	hidden, works := map[string]bool{}, map[string]bool{}
	for _, x := range items {
		stem := strings.TrimSuffix(x.Name, path.Ext(x.Name))
		if code := planCode(stem); code != "" && codes[code] {
			hidden[x.ID] = true
			if key := workID(x.details); key != "" {
				works[key] = true
			}
		}
	}
	if len(works) > 0 {
		for _, x := range items {
			if works[workID(x.details)] {
				hidden[x.ID] = true
			}
		}
	}
	return hidden, nil
}
