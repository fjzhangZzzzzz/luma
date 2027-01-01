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
	rows, e := db.Query(`SELECT code,'' FROM candidates WHERE status='archived'
 UNION ALL SELECT '',media_id FROM preview_decisions WHERE decision='archive'`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	codes, archived := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var code, id string
		if e = rows.Scan(&code, &id); e != nil {
			return nil, e
		}
		if id != "" {
			archived[id] = true
		} else {
			codes[code] = true
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if len(codes)+len(archived) == 0 {
		return nil, nil
	}
	hidden, works := map[string]bool{}, map[string]bool{}
	for _, x := range items {
		stem := strings.TrimSuffix(x.Name, path.Ext(x.Name))
		if code := planCode(stem); archived[x.ID] || (code != "" && codes[code]) {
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
