package main

import (
	"database/sql"
	"encoding/json"
	"errors"
)

var (
	errRelinkGuest    = errors.New("revoke selected device access before relinking")
	errRelinkConflict = errors.New("unsafe or conflicting owner relink")
)

// Pairing tables may not exist on a library that has never enabled devices.
// Check both records independently, including stale or malformed scopes.
func checkRelinkGuests(tx *sql.Tx, oldID, newID string) error {
	var scopes, guests bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='device_scopes'),
 EXISTS(SELECT 1 FROM sqlite_master WHERE name='guest_state')`).Scan(&scopes, &guests); err != nil {
		return err
	}
	if guests {
		var found bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM guest_state WHERE id IN (?,?))", oldID, newID).Scan(&found); err != nil {
			return err
		}
		if found {
			return errRelinkGuest
		}
	}
	if !scopes {
		return nil
	}
	rows, err := tx.Query("SELECT ids FROM device_scopes")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return err
		}
		var list []string
		if json.Unmarshal([]byte(raw), &list) != nil {
			return errRelinkGuest
		}
		ids := selectedIDs(list)
		if ids == nil || ids[oldID] || ids[newID] {
			return errRelinkGuest
		}
	}
	return rows.Err()
}

// A relink moves only owner state. Never redirect an old URL or authorize a
// device for the new path. Each destination can later be moved forward once.
func relinkOwner(db *sql.DB, oldID, newID string, apply bool) error {
	if oldID == newID || !selectedMediaID.MatchString(oldID) || !selectedMediaID.MatchString(newID) {
		return errRelinkConflict
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkRelinkGuests(tx, oldID, newID); err != nil {
		return err
	}
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS owner_relinks(old_id TEXT PRIMARY KEY,new_id TEXT NOT NULL UNIQUE)`); err != nil {
		return err
	}
	// A shared work favorite already follows the work. Never overwrite it with
	// a stale per-file flag. Legacy rows without a known work cannot join one.
	var s state
	var work string
	err = tx.QueryRow(`SELECT o.favorite,o.rating,o.reason,o.position,o.duration,o.updated,COALESCE(a.work,'')
 FROM media o JOIN media n ON n.source=o.source
 JOIN active a ON a.id=n.id LEFT JOIN media_works h ON h.id=o.id
 WHERE o.id=? AND n.id=? AND o.source<>''
 AND NOT EXISTS(SELECT 1 FROM active WHERE id=o.id)
 AND COALESCE(h.work,'')=COALESCE(a.work,'')
 AND n.favorite=0 AND n.rating='' AND n.reason='' AND n.position=0 AND n.duration=0 AND n.updated=0
 AND NOT EXISTS(SELECT 1 FROM owner_relinks WHERE old_id IN (o.id,n.id) OR new_id=n.id)`, oldID, newID).Scan(&s.Favorite, &s.Rating, &s.Reason, &s.T, &s.D, &s.At, &work)
	if err == sql.ErrNoRows {
		return errRelinkConflict
	}
	if err != nil {
		return err
	}
	if work != "" {
		s.Favorite = false
	}
	if s == (state{}) {
		return errRelinkConflict
	}
	if !apply {
		return nil
	}
	one := func(query string, args ...any) error {
		result, e := tx.Exec(query, args...)
		if e != nil {
			return e
		}
		if n, e := result.RowsAffected(); e != nil || n != 1 {
			return errRelinkConflict
		}
		return nil
	}
	if err = one("INSERT INTO owner_relinks(old_id,new_id) VALUES(?,?)", oldID, newID); err != nil {
		return err
	}
	if err = one("UPDATE media SET favorite=?,rating=?,reason=?,position=?,duration=?,updated=? WHERE id=?", s.Favorite, s.Rating, s.Reason, s.T, s.D, s.At, newID); err != nil {
		return err
	}
	if err = one("UPDATE media SET favorite=0,rating='',reason='',position=0,duration=0,updated=0 WHERE id=?", oldID); err != nil {
		return err
	}
	return tx.Commit()
}
