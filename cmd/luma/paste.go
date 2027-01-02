package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type pastePlan struct {
	Preview    string          `json:"preview"`
	Items      []feedCandidate `json:"items"`
	Duplicates int             `json:"duplicates"`
	Skipped    int             `json:"skipped"`
}

func planPaste(tx *sql.Tx, text string) (pastePlan, error) {
	plan := pastePlan{Items: []feedCandidate{}}
	seen := map[string]bool{}
	n := 0
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line := strings.Join(strings.Fields(raw), " ")
		if line == "" {
			continue
		}
		n++
		if n > 200 {
			return plan, errCandidate
		}
		v, ok := syndicationCandidate(line, candidateFeatures{})
		if !ok || strings.IndexFunc(line, unicode.IsControl) >= 0 || strings.ContainsAny(line, `/\`) || strings.Contains(strings.ToLower(line), "www.") {
			plan.Skipped++
			continue
		}
		if seen[v.Code] {
			plan.Duplicates++
			continue
		}
		seen[v.Code] = true
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM candidates WHERE code=?)", v.Code).Scan(&exists); err != nil {
			return plan, err
		}
		if exists {
			plan.Duplicates++
			continue
		}
		plan.Items = append(plan.Items, v)
	}
	if n == 0 {
		return plan, errCandidate
	}
	return bindPreview(text, plan)
}

func planListing(tx *sql.Tx, text string) (pastePlan, error) {
	plan := pastePlan{Items: []feedCandidate{}}
	data, err := listingJSON([]byte(text))
	var items []feedCandidate
	if err != nil || json.Unmarshal(data, &items) != nil {
		return plan, errCandidate
	}
	for _, item := range items {
		var exists bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM candidates WHERE code=?)", item.Code).Scan(&exists); err != nil {
			return plan, err
		}
		if exists {
			plan.Duplicates++
			continue
		}
		plan.Items = append(plan.Items, item)
	}
	return bindPreview("listing:"+text, plan)
}

func bindPreview(text string, plan pastePlan) (pastePlan, error) {
	// Bind the review to the exact input and currently eligible rows, without
	// saving pasted text or allocating server-side preview sessions.
	payload, err := json.Marshal([]any{text, plan})
	if err != nil {
		return plan, err
	}
	plan.Preview = fmt.Sprintf("%x", sha256.Sum256(payload))
	return plan, nil
}

func registerPaste(mux *http.ServeMux, db *sql.DB) {
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		listing := r.URL.Path == "/api/v1/review/listing"
		limit := int64(256 << 10)
		if listing {
			limit = 6 << 20
		}
		var text, preview string
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil || !utf8.Valid(raw) {
			w.WriteHeader(400)
			return
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		fields := map[string]any{"text": &text, "preview": &preview}
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
			w.WriteHeader(400)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		planner := planPaste
		if listing {
			planner = planListing
		}
		plan, err := planner(tx, text)
		if err == errCandidate {
			w.WriteHeader(400)
			return
		}
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if preview == "" {
			tx.Rollback()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(plan)
			return
		}
		if preview != plan.Preview || len(plan.Items) == 0 {
			w.WriteHeader(409)
			return
		}
		for _, item := range plan.Items {
			id, err := insertCandidate(tx, item.queueInput)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			if err = saveCandidateFeatures(tx, item.Code, item.candidateFeatures); err != nil {
				w.WriteHeader(500)
				return
			}
			if _, err = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'import','pending',?)", id, time.Now().UnixMilli()); err != nil {
				w.WriteHeader(500)
				return
			}
		}
		if tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	}
	mux.HandleFunc("/api/v1/review/paste", handle)
	mux.HandleFunc("/api/v1/review/listing", handle)
}
