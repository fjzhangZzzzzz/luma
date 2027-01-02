package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// A preview decision belongs to the matched library file. A later file with
// the same name in another directory must not inherit it.
type previewKey struct {
	candidate int64
	media     string
}
type previewDecision struct {
	CanDecide bool   `json:"canDecide,omitempty"`
	Decision  string `json:"decision,omitempty"`
	Version   int64  `json:"decisionVersion,omitempty"`
}

func readDecisions(db *sql.DB) (map[previewKey]previewDecision, error) {
	rows, err := db.Query("SELECT candidate,media_id,decision,version FROM preview_decisions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[previewKey]previewDecision{}
	for rows.Next() {
		var k previewKey
		var v previewDecision
		if err := rows.Scan(&k.candidate, &k.media, &v.Decision, &v.Version); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
func registerPreviewDecisions(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("POST /api/v1/dispatch/decision", decidePreview(db, nil))
}
func decidePreview(db *sql.DB, source *previewSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !localJSONPost(r) {
			w.WriteHeader(403)
			return
		}
		var k previewKey
		var v previewDecision
		var confirm bool
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		fields := map[string]any{"id": &k.candidate, "mediaId": &k.media, "decision": &v.Decision, "version": &v.Version, "confirm": &confirm}
		if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF || !confirm || k.candidate <= 0 || k.media == "" || v.Version < 0 || (v.Decision != "keep" && v.Decision != "archive" && v.Decision != "upgrade") {
			w.WriteHeader(400)
			return
		}
		files, err := source.snapshot(r.Context(), db, k.candidate)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		defer tx.Rollback()
		var media, old string
		var version int64
		if source != nil {
			var name string
			err = tx.QueryRow(`SELECT t.filename,coalesce(p.decision,''),coalesce(p.version,0)
 FROM dispatch_outbox d JOIN staged_targets t ON t.candidate=d.candidate JOIN candidates c ON c.id=d.candidate
 LEFT JOIN preview_decisions p ON p.candidate=d.candidate AND p.media_id=?
 WHERE (t.scope='' OR t.scope=?) AND d.candidate=? AND c.status='approved' AND d.status='accepted' AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='staged-import')`, k.media, source.scope(), k.candidate).Scan(&name, &old, &version)
			if err == nil {
				media, _ = source.identity(files, name)
			}
		} else {
			err = tx.QueryRow(`SELECT m.id,coalesce(p.decision,''),coalesce(p.version,0)
 FROM dispatch_outbox d JOIN candidates c ON c.id=d.candidate
 JOIN media m ON m.name=d.target JOIN active a ON a.id=m.id
 LEFT JOIN preview_decisions p ON p.candidate=d.candidate AND p.media_id=m.id
 WHERE d.candidate=? AND c.status='approved' AND d.status='accepted' AND m.source<>'NFO'
 GROUP BY d.candidate HAVING count(*)=1`, k.candidate).Scan(&media, &old, &version)
		}
		if err == sql.ErrNoRows {
			w.WriteHeader(409)
			return
		}
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if media != k.media || version != v.Version || old == v.Decision {
			w.WriteHeader(409)
			return
		}
		res, err := tx.Exec(`INSERT INTO preview_decisions(candidate,media_id,decision,version) VALUES(?,?,?,?)
 ON CONFLICT(candidate,media_id) DO UPDATE SET decision=excluded.decision,version=excluded.version`, k.candidate, k.media, v.Decision, version+1)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			w.WriteHeader(500)
			return
		}
		res, err = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,?,'approved',?)", k.candidate, "preview-"+v.Decision, time.Now().UnixMilli())
		if err != nil {
			w.WriteHeader(500)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 || tx.Commit() != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	}
}
