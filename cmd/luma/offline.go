package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Only the canonical v1 hash survives parsing. Never visit tracker or display URLs.
var infoHashPattern = regexp.MustCompile("^[0-9a-f]{40}$")

func magnetHash(raw string) string {
	if len(raw) > 8192 || !strings.HasPrefix(raw, "magnet:?") || strings.ContainsAny(raw, "#\r\n") {
		return ""
	}
	q, err := url.ParseQuery(strings.TrimPrefix(raw, "magnet:?"))
	if err != nil || len(q["xt"]) != 1 {
		return ""
	}
	for k := range q {
		if strings.EqualFold(k, "xt") && k != "xt" {
			return ""
		}
	}
	hash, ok := strings.CutPrefix(strings.ToLower(q.Get("xt")), "urn:btih:")
	if !ok || !infoHashPattern.MatchString(hash) {
		return ""
	}
	return hash
}

func previewOfflineInventory(db *sql.DB, file string) error {
	manifest, err := loadReceiver(file, &receiver{cloud: &previewSource{}}, 10000)
	if err != nil || len(manifest.versions) == 0 {
		return os.ErrInvalid
	}
	return receiverVersions(db, manifest)
}

func newOfflineReceiver(file string, source *previewSource, writeToken string, limit int64) (*receiver, error) {
	if source == nil || source.root != nil || !source.valid("", "") || limit <= 0 || strings.TrimSpace(writeToken) == "" || strings.TrimSpace(writeToken) != writeToken || strings.ContainsAny(writeToken, "\r\n") || writeToken == strings.TrimSpace(source.token) {
		return nil, os.ErrInvalid
	}
	return loadReceiver(file, &receiver{cloud: source, writeToken: writeToken}, limit)
}

func (x *receiver) submitOffline(parent context.Context, db *sql.DB, v dispatchRequest, file delivery) int {
	if !persistentDispatchDB(db) {
		return 500
	}
	plan, err := readPlan(db)
	if err != nil {
		return 500
	}
	allowed := false
	for _, p := range plan {
		if v.matches(p) {
			allowed = true
			break
		}
	}
	if !allowed {
		return 409
	}
	receipt := "openlist115:" + identify("btih", "", file.url)
	var reserved bool
	if err := db.QueryRowContext(parent, "SELECT EXISTS(SELECT 1 FROM dispatch_outbox WHERE candidate=? OR source_id=? OR target=? OR request_id=?) OR EXISTS(SELECT 1 FROM offline_receipts WHERE scope=? AND filename=? COLLATE NOCASE)", v.ID, v.SourceID, v.Target, receipt, x.cloud.scope(), file.filename).Scan(&reserved); err != nil {
		return 500
	}
	if reserved {
		return 409
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	s := x.cloud
	// Check all directory entries, including folders and incomplete videos.
	names := map[string]bool{}
	if _, err := remoteListing(ctx, s.base, s.dir, s.token, nil, true, names); err != nil {
		return 502
	}
	for name := range names {
		if strings.EqualFold(name, v.Target) || strings.EqualFold(name, file.filename) {
			return 409
		}
	}
	body, _ := json.Marshal(map[string]any{
		"path": s.dir, "urls": []string{"magnet:?xt=urn:btih:" + file.url},
		"tool": "115 Open", "delete_policy": "delete_never",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/api/fs/add_offline_download", bytes.NewReader(body))
	if err != nil {
		return 500
	}
	req.Header.Set("Authorization", x.writeToken)
	req.Header.Set("Content-Type", "application/json")
	req.GetBody = nil
	// Same content cannot be submitted again under another candidate or source ID.
	if status := reserveDispatch(db, v, receipt); status != 0 {
		return status
	}
	var reply struct {
		Code int
		Data struct{ Tasks []struct{ ID string } }
	}
	if !offlineResponse(req, &reply) || reply.Code != 200 || len(reply.Data.Tasks) != 1 || !taskIDPattern.MatchString(reply.Data.Tasks[0].ID) {
		return 502
	}
	// OpenList queued the job. Only a later staged listing can enable playback.
	if !acceptWithReceipt(db, v.ID, x.cloud.scope(), reply.Data.Tasks[0].ID, file.filename) {
		return 502
	}
	return 204
}

var taskIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func offlineResponse(req *http.Request, reply any) bool {
	c := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	return err == nil && len(raw) <= 65536 && res.StatusCode == 200 && json.Unmarshal(raw, reply) == nil
}

func (s *previewSource) scope() string {
	if s == nil || s.root != nil {
		return ""
	}
	return identify("offline", s.base, s.dir)
}

// Only ask for a task created by this installation, never the account queue.
// Return no provider paths, raw status, names, task IDs or provider errors.
func (x *receiver) offlineStatus(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	w.Header().Set("Cache-Control", "no-store")
	if x.cloud == nil || !localAdminRequest(r) || r.Method != "GET" {
		w.WriteHeader(403)
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		w.WriteHeader(400)
		return
	}
	var task string
	if err := db.QueryRowContext(r.Context(), `SELECT o.task_id FROM offline_receipts o JOIN dispatch_outbox d USING(candidate)
 WHERE o.candidate=? AND o.scope=? AND d.status='accepted'`, id, x.cloud.scope()).Scan(&task); err != nil || !taskIDPattern.MatchString(task) {
		w.WriteHeader(404)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", x.cloud.base+"/api/task/offline_download/info?tid="+url.QueryEscape(task), nil)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	req.Header.Set("Authorization", x.writeToken)
	var reply struct {
		Code int
		Data struct {
			ID       string
			State    *int
			Progress *float64
		}
	}
	if !offlineResponse(req, &reply) || reply.Code != 200 || reply.Data.ID != task || reply.Data.State == nil || reply.Data.Progress == nil {
		w.WriteHeader(502)
		return
	}
	// OpenList v4.2.10 uses tache v0.2.2.
	states := [...]string{"pending", "running", "succeeded", "canceling", "canceled", "retrying", "failing", "failed", "retrying", "retrying"}
	state, progress := *reply.Data.State, *reply.Data.Progress
	if state < 0 || state >= len(states) || progress < 0 || progress > 100 {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"state": states[state], "progress": progress})
}
