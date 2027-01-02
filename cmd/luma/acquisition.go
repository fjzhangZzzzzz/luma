package main

import "database/sql"

// 文件名匹配只提供试看，不能证明已交付，也不会改变服务商记录。
// 每次读取时重新计算，确保已删除的文件不再显示。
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
