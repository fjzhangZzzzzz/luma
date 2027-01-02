package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 解析后只保留规范化的 v1 哈希值。禁止访问 tracker 或展示用 URL。
var infoHashPattern = regexp.MustCompile("^[0-9a-f]{40}$")

// 仅接受由操作员列出的无凭据公开文件地址。任务提供方会收到完整来源。
func validOfflineHTTPS(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || !validDiscoveryURL(raw) {
		return false
	}
	u, _ := url.Parse(raw)
	host := strings.ToLower(u.Hostname())
	return net.ParseIP(host) == nil && u.Port() == "" && strings.Contains(host, ".") && !strings.HasSuffix(host, ".") && !strings.HasSuffix(host, ".local") && !strings.HasSuffix(host, ".localhost") && video(filepath.Base(u.Path))
}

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
	x, err := offlineCloud(source, writeToken, limit)
	if err != nil {
		return nil, err
	}
	return loadReceiver(file, x, limit)
}
func offlineCloud(source *previewSource, writeToken string, limit int64) (*receiver, error) {
	if source == nil || source.root != nil || !source.valid("", "") || limit <= 0 || strings.TrimSpace(writeToken) == "" || strings.TrimSpace(writeToken) != writeToken || strings.ContainsAny(writeToken, "\r\n") || writeToken == strings.TrimSpace(source.token) {
		return nil, os.ErrInvalid
	}
	return &receiver{cloud: source, writeToken: writeToken}, nil
}

func (x *receiver) submitOffline(parent context.Context, db *sql.DB, v dispatchRequest, file delivery) int {
	return x.submitChecked(parent, db, v, file, nil)
}
func (x *receiver) submitChecked(parent context.Context, db *sql.DB, v dispatchRequest, file delivery, offer *weeklyOffer) int {
	if !persistentDispatchDB(db) {
		return 500
	}
	if offer == nil {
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
	}
	kind, link := "btih", "magnet:?xt=urn:btih:"+file.url
	if validOfflineHTTPS(file.url) {
		kind, link = "https", file.url
	}
	receipt := "openlist115:" + identify(kind, "", file.url)
	var reserved bool
	if err := db.QueryRowContext(parent, "SELECT EXISTS(SELECT 1 FROM dispatch_outbox WHERE candidate=? OR source_id=? OR target=? OR request_id=?) OR EXISTS(SELECT 1 FROM offline_receipts LEFT JOIN offline_packages USING(candidate) WHERE scope=? AND (filename COLLATE NOCASE IN (?,?) OR folder COLLATE NOCASE IN (?,?)))", v.ID, v.SourceID, v.Target, receipt, x.cloud.scope(), file.filename, file.folder, file.filename, file.folder).Scan(&reserved); err != nil {
		return 500
	}
	if reserved {
		return 409
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	s := x.cloud
	// 提交前强制刷新，避免暂存缓存漏掉刚落地的同名文件或目录。
	fresh := map[string]bool{}
	if _, err := remoteEntries(ctx, s.base, s.dir, x.writeToken, nil, false, true, fresh, nil); err != nil {
		return 502
	}
	// 只读身份必须能看到相同的目录项，否则暂缓提交。
	names := map[string]bool{}
	if _, err := remoteListing(ctx, s.base, s.dir, s.token, nil, true, names); err != nil {
		return 502
	}
	if !maps.Equal(fresh, names) {
		return 409
	}
	for name := range names {
		if strings.EqualFold(name, v.Target) || strings.EqualFold(name, file.filename) || (file.folder != "" && strings.EqualFold(name, file.folder)) {
			return 409
		}
	}
	req, err := s.offlineRequest(ctx, link, x.writeToken)
	if err != nil {
		return 500
	}
	// 同一内容不得换用其他候选项或来源 ID 重复提交。
	if status := reserveChecked(db, v, receipt, x.budget, file.Bytes, offer); status != 0 {
		return status
	}
	task, ok := sendOfflineOnce(req)
	if !ok {
		return 502
	}
	// OpenList 已将任务加入队列。须等后续暂存区清单确认后才能播放。
	if !acceptCheckedDelivery(db, v.ID, x.cloud.scope(), task, file.filename, file.Bytes, file.expectedSHA, file.folder, file.videoBytes) {
		return 502
	}
	return 204
}

func (s *previewSource) offlineRequest(ctx context.Context, link, writeToken string) (*http.Request, error) {
	body, _ := json.Marshal(map[string]any{
		"path": s.dir, "urls": []string{link},
		// 支持此扩展的接收端仍可轮询状态，但不得自动重新提交任务。
		"tool": "115 Open", "delete_policy": "delete_never", "no_auto_retry": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/api/fs/add_offline_download", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", writeToken)
	req.Header.Set("Content-Type", "application/json")
	req.GetBody = nil
	return req, nil
}

// 不重放请求。缺少唯一可核对回执时交给原任务对账。
func sendOfflineOnce(req *http.Request) (string, bool) {
	var reply struct {
		Code int
		Data struct{ Tasks []struct{ ID string } }
	}
	if !offlineResponse(req, &reply) || reply.Code != 200 || len(reply.Data.Tasks) != 1 || !taskIDPattern.MatchString(reply.Data.Tasks[0].ID) {
		return "", false
	}
	return reply.Data.Tasks[0].ID, true
}

var duplicate115 = regexp.MustCompile(`(^|[^0-9])10008([^0-9]|$)`)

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

// OpenList 仅允许具有目录写权限的身份刷新缓存。这里限定为已受理回执的目录，
// 不传回目录内容；后续文件匹配和试看仍由只读身份完成。
func (x *receiver) refreshDelivery(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	w.Header().Set("Cache-Control", "no-store")
	s := x.cloud
	if s == nil || x.writeToken == "" || !localJSONPost(r) {
		w.WriteHeader(403)
		return
	}
	var id int64
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
	if dec.Decode(&id) != nil || id <= 0 || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	var folder string
	if db.QueryRowContext(r.Context(), `SELECT coalesce(nullif(p.folder,''),o.filename)
 FROM offline_receipts o JOIN dispatch_outbox d USING(candidate)
 LEFT JOIN offline_packages p USING(candidate) JOIN candidates c ON c.id=o.candidate
 WHERE o.candidate=? AND o.scope=? AND d.status='accepted' AND c.status='approved'
 AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=o.candidate AND e.action='staged-import')`, id, s.scope()).Scan(&folder) != nil || !validPackageFolder(folder) {
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	found := false
	_, err := remoteEntries(ctx, s.base, s.dir, x.writeToken, func(name string) error {
		if name == folder {
			found = true
		}
		return nil
	}, false, true, nil, nil)
	if err == nil && found {
		_, err = remoteEntries(ctx, s.base, strings.TrimSuffix(s.dir, "/")+"/"+folder, x.writeToken, nil, false, true, nil, nil)
	}
	if err != nil {
		w.WriteHeader(502)
		return
	}
	w.WriteHeader(204)
}

// 只查询本实例创建的任务，禁止查询整个账户的队列。
// 不得返回服务商路径、原始状态、名称、任务 ID 或服务商错误。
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
	result, status := x.taskStatus(r.Context(), db, id)
	if status != 200 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}
func (x *receiver) completed(ctx context.Context, db *sql.DB, id int64) bool {
	result, status := x.taskStatus(ctx, db, id)
	return status == 200 && result["state"] == "succeeded"
}
func (x *receiver) taskStatus(ctx context.Context, db *sql.DB, id int64) (map[string]any, int) {
	var task string
	if err := db.QueryRowContext(ctx, `SELECT o.task_id FROM offline_receipts o JOIN dispatch_outbox d USING(candidate)
 WHERE o.candidate=? AND o.scope=? AND d.status='accepted'`, id, x.cloud.scope()).Scan(&task); err != nil || !taskIDPattern.MatchString(task) {
		return nil, 404
	}
	req, err := http.NewRequestWithContext(ctx, "POST", x.cloud.base+"/api/task/offline_download/info?tid="+url.QueryEscape(task), nil)
	if err != nil {
		return nil, 500
	}
	req.Header.Set("Authorization", x.writeToken)
	var reply struct {
		Code int
		Data struct {
			ID       string
			State    *int
			Progress *float64
			Error    string
		}
	}
	if !offlineResponse(req, &reply) || reply.Code != 200 || reply.Data.ID != task || reply.Data.State == nil || reply.Data.Progress == nil {
		return nil, 502
	}
	// OpenList v4.2.10 使用 tache v0.2.2。
	states := [...]string{"pending", "running", "succeeded", "canceling", "canceled", "retrying", "failing", "failed", "retrying", "retrying"}
	state, progress := *reply.Data.State, *reply.Data.Progress
	if state < 0 || state >= len(states) || progress < 0 || progress > 100 {
		return nil, 502
	}

	result := map[string]any{"state": states[state], "progress": progress}
	// 只返回固定类别，避免原始错误携带来源地址和凭据。
	if states[state] == "failed" && strings.Contains(reply.Data.Error, "任务已存在") && duplicate115.MatchString(reply.Data.Error) {
		result["reason"] = "duplicate"
	} else if states[state] == "failed" && (reply.Data.Error == "failed to get status of "+task+", retried 6 times" || reply.Data.Error == "failed to download "+task+", error: the task has been deleted") {
		// 保留 OpenList 的终态，同时标明云端交付仍待核实。仅按当前回执匹配。
		result["reason"] = "status_unavailable"
	}
	return result, 200
}

type offlineBudget struct{ tasks, bytes, parallel int64 }

func (b offlineBudget) valid() bool {
	return b == (offlineBudget{}) || min(b.tasks, b.bytes, b.parallel) > 0
}

// 在派发占位写入后、提交事务前核对本库的实际用量。受理时间可能跨日，
// 日界以首次占位事件为准。尚无回执时无法确认字节数，当天暂停新增任务。
func (b offlineBudget) check(tx *sql.Tx, id, size int64, at time.Time) int {
	if b == (offlineBudget{}) {
		return 0
	}
	if !b.valid() || size <= 0 {
		return 422
	}
	start := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location()).UnixMilli()
	rows, err := tx.Query(`SELECT coalesce((SELECT min(e.at) FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='dispatch-unknown'),d.at),
 coalesce(z.expected,0),d.status='unknown' OR (NOT EXISTS(SELECT 1 FROM preview_decisions p WHERE p.candidate=d.candidate) AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='staged-import'))
 FROM dispatch_outbox d LEFT JOIN offline_sizes z USING(candidate)
 WHERE d.request_id LIKE 'openlist115:%' AND d.candidate<>?`, id)
	if err != nil {
		return 500
	}
	defer rows.Close()
	for rows.Next() {
		var when, n int64
		var pending bool
		if rows.Scan(&when, &n, &pending) != nil {
			return 500
		}
		if pending {
			b.parallel--
		}
		if when >= start {
			b.tasks--
			if n <= 0 || n > b.bytes {
				return 429
			}
			b.bytes -= n
		}
	}
	if rows.Err() != nil {
		return 500
	}
	if b.tasks <= 0 || b.parallel <= 0 || size > b.bytes {
		return 429
	}
	return 0
}
