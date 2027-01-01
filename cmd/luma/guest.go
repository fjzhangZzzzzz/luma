package main

import (
	"database/sql"
	"net/http"
	"strings"
)

type guestKey struct{}
type guestAccess struct {
	Device int64
	IDs    map[string]bool
}

func initGuestState(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS guest_state(
 device INTEGER NOT NULL, id TEXT NOT NULL,
 favorite INTEGER NOT NULL DEFAULT 0, rating TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
 position REAL NOT NULL DEFAULT 0,duration REAL NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(device,id))`)
	return err
}

func guestFrom(r *http.Request) (guestAccess, bool) {
	g, ok := r.Context().Value(guestKey{}).(guestAccess)
	return g, ok
}

func (g guestAccess) permits(route string) bool {
	switch route {
	case "/api/v1/library", "/api/v1/state", "/api/v1/recommendations":
		return true
	}
	for _, prefix := range []string{"/api/v1/media/", "/api/v1/poster/", "/api/v1/backdrop/"} {
		if id, ok := strings.CutPrefix(route, prefix); ok {
			return g.IDs[id]
		}
	}
	return false
}

func requestStates(db *sql.DB, r *http.Request) (map[string]state, error) {
	g, ok := guestFrom(r)
	if !ok {
		return readStates(db)
	}
	rows, err := db.Query("SELECT id,favorite,rating,reason,position,duration,updated FROM guest_state JOIN active USING(id) WHERE device=?", g.Device)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]state{}
	for rows.Next() {
		var id string
		var s state
		if err = rows.Scan(&id, &s.Favorite, &s.Rating, &s.Reason, &s.T, &s.D, &s.At); err != nil {
			return nil, err
		}
		if g.IDs[id] {
			m[id] = s
		}
	}
	return m, rows.Err()
}
