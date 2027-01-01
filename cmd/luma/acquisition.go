package main

import "database/sql"

// A filename match offers a preview. It does not prove delivery or change
// the provider record. Recompute on each read so deleted files disappear.
type acquisitionMatch struct {
	MediaID   string `json:"mediaId,omitempty"`
	Ambiguous bool   `json:"ambiguous,omitempty"`
	Rating    string `json:"rating,omitempty"`
}

func acquisitionIndex(db *sql.DB) (map[string]acquisitionMatch, error) {
	rows, err := db.Query(`SELECT name,id,rating FROM media JOIN active USING(id) WHERE source<>'NFO'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]acquisitionMatch{}
	for rows.Next() {
		var name string
		var value acquisitionMatch
		if err = rows.Scan(&name, &value.MediaID, &value.Rating); err != nil {
			return nil, err
		}
		if _, found := result[name]; found {
			value = acquisitionMatch{Ambiguous: true}
		}
		result[name] = value
	}
	return result, rows.Err()
}
