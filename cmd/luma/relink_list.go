package main

import (
	"database/sql"
	"encoding/json"
	"io"
)

func listRelinkIDs(db *sql.DB, w io.Writer) error {
	rows, e := db.Query("SELECT m.id,m.name,m.source,a.id IS NOT NULL FROM media m LEFT JOIN active a USING(id) ORDER BY m.id")
	if e != nil {
		return e
	}
	defer rows.Close()
	enc := json.NewEncoder(w)
	for rows.Next() {
		var id, name, source string
		var active bool
		if e = rows.Scan(&id, &name, &source, &active); e != nil {
			return e
		}
		if e = enc.Encode(map[string]any{"id": id, "name": name, "source": source, "active": active}); e != nil {
			return e
		}
	}
	return rows.Err()
}
