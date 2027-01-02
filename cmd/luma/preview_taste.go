package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

type previewTaste struct {
	Rating  string `json:"rating"`
	Reason  string `json:"reason"`
	Version int64  `json:"version"`
}

func registerPreviewTaste(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("/api/v1/review/taste", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var t previewTaste
		var id int64
		fields := map[string]any{"id": &id, "rating": &t.Rating, "reason": &t.Reason, "version": &t.Version}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || id <= 0 || t.Version < 0 ||
			(t.Rating != "like" && t.Rating != "dislike" && t.Rating != "") || (t.Rating == "" && t.Reason != "") ||
			(t.Reason != "" && t.Reason != "cast" && t.Reason != "theme" && t.Reason != "story") {
			w.WriteHeader(400)
			return
		}
		result, err := db.ExecContext(r.Context(), `INSERT INTO preview_taste(candidate,rating,reason,version)
 SELECT c.id,?,?,?+1 FROM candidates c JOIN dispatch_outbox d ON d.candidate=c.id
 WHERE c.id=? AND c.status='approved' AND d.status='accepted'
 AND EXISTS(SELECT 1 FROM preview_decisions p WHERE p.candidate=c.id)
 AND coalesce((SELECT version FROM preview_taste WHERE candidate=c.id),0)=?
 ON CONFLICT(candidate) DO UPDATE SET rating=excluded.rating,reason=excluded.reason,version=excluded.version`, t.Rating, t.Reason, t.Version, id, t.Version)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			w.WriteHeader(409)
			return
		}
		w.WriteHeader(204)
	})
}

// Learn once per candidate. A linked owner's explicit feedback takes precedence.
func applyPreviewTaste(db *sql.DB, items *[]item, states map[string]state) error {
	rows, err := db.Query(`SELECT t.candidate,t.rating,t.reason,f.features,coalesce(i.media_id,''),d.target
 FROM preview_taste t JOIN candidate_features f ON f.candidate=t.candidate
 JOIN candidates c ON c.id=t.candidate JOIN dispatch_outbox d ON d.candidate=c.id
 LEFT JOIN import_evidence i ON i.candidate=t.candidate
 WHERE c.status='approved' AND d.status='accepted' AND t.rating<>'' ORDER BY t.candidate`)
	if err != nil {
		return err
	}
	defer rows.Close()
	rated := map[string]bool{}
	for _, x := range *items {
		if s := states[x.ID]; s.Rating != "" || s.Favorite {
			rated[x.Name] = true
		}
	}
	for rows.Next() {
		var id int64
		var s state
		var raw, media, target string
		if err = rows.Scan(&id, &s.Rating, &s.Reason, &raw, &media, &target); err != nil {
			return err
		}
		if owner := states[media]; owner.Rating != "" || owner.Favorite || rated[target] {
			continue
		}
		var f candidateFeatures
		if err = json.Unmarshal([]byte(raw), &f); err != nil {
			return err
		}
		key := "preview:" + strconv.FormatInt(id, 10)
		*items = append(*items, item{ID: key, details: metadata{Actors: f.Actors, Genres: f.Genres, Plot: f.Plot}})
		states[key] = s
	}
	return rows.Err()
}
