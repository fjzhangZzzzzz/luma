package main

import (
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
)

type feedbackExample struct {
	ID        int64  `json:"id"`
	Direction string `json:"direction"`
	Label     string `json:"label"`
}
type feedbackImpact struct {
	Up       int               `json:"up"`
	Down     int               `json:"down"`
	Examples []feedbackExample `json:"examples"`
}
type feedbackComparison struct {
	id    string
	omit  map[string]bool
	delta map[int64]float64
}

// Both scores use the same work groups, preview evidence, and feature frequencies.
// Actor preferences and candidate interests add identical offsets on both sides.
func (c *feedbackComparison) compare(states map[string]state, score func(map[string]state) []recommendation, current []recommendation, review map[string]int64) {
	s := states[c.id]
	if s.Rating == "" {
		return
	}
	without := maps.Clone(states)
	s.Rating, s.Reason = "", ""
	without[c.id] = s
	for _, row := range current {
		c.delta[review[row.ID]] = row.Score
	}
	for _, row := range score(without) {
		c.delta[review[row.ID]] -= row.Score
	}
}

func registerFeedbackImpact(mux *http.ServeMux, items []item, db *sql.DB) {
	mux.HandleFunc("GET /api/v1/feedback-impact/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || r.Method != "GET" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			w.WriteHeader(404)
			return
		}
		id := r.PathValue("id")
		var rating, reason string
		err := db.QueryRow(`SELECT rating,reason FROM media JOIN active USING(id)
 WHERE id=? AND EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='private_library')`, id).Scan(&rating, &reason)
		if err == sql.ErrNoRows {
			w.WriteHeader(404)
			return
		}
		if err != nil {
			w.WriteHeader(500)
			return
		}
		out := feedbackImpact{Examples: []feedbackExample{}}
		if rating != "" && reason != "quality" && reason != "subtitles" && reason != "duplicate" {
			prefs, err := readReviewActors(db)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			c := feedbackComparison{id: id, omit: map[string]bool{}, delta: map[int64]float64{}}
			rows, err := rankShortlist(db, items, prefs.Actors, true, &c)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			for _, row := range rows {
				delta := c.delta[row.ID]
				if delta == 0 || row.Summary == nil || c.omit[row.Summary.Code] || (row.Interest != nil && row.Interest.Choice == "skip") {
					continue
				}
				direction := "up"
				if delta > 0 {
					out.Up++
				} else {
					out.Down++
					direction = "down"
				}
				if len(out.Examples) < 3 {
					label := row.Summary.Title
					if label == "" {
						label = row.Summary.Code
					}
					out.Examples = append(out.Examples, feedbackExample{row.ID, direction, label})
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
}
