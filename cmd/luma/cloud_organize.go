package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// 入口只接收候选 ID 和快照标识。账号路径、文件名、大小均取自服务端回执。
type cloudOrganizer struct {
	db          *sql.DB
	library     *previewSource
	receiver    *receiver
	ops         cloudOps
	cleaner     cloudOps
	stage, dest string
	metadata    *os.Root
	scrape      weeklyScrape
	refresh     func() bool
	lock        sync.Mutex
}
type cloudReceipt struct {
	ID                               int64
	Code, Target, Folder, Name, Task string
	Video, Total                     int64
}
type cloudPreview struct {
	ID        int64    `json:"id"`
	Target    string   `json:"target"`
	Bytes     int64    `json:"bytes"`
	Subtitles []string `json:"subtitles"`
	Trash     []string `json:"trash"`
	Held      []string `json:"held"`
	Blocked   string   `json:"blocked"`
	Revision  string   `json:"revision"`
	dir       string
	moves     []cloudMove
	discard   []cloudFile
}
type cloudSelection struct {
	ID       int64  `json:"id"`
	Revision string `json:"revision"`
}
type cloudResult struct {
	ID       int64  `json:"id"`
	Message  string `json:"message"`
	Imported bool   `json:"imported"`
}

func (a *cloudOrganizer) receipts(ctx context.Context) ([]cloudReceipt, error) {
	rows, e := a.db.QueryContext(ctx, `SELECT d.candidate,c.code,d.target,coalesce(p.folder,''),o.filename,o.task_id,coalesce(p.video_bytes,z.expected),z.expected
 FROM dispatch_outbox d JOIN offline_receipts o USING(candidate) JOIN offline_sizes z USING(candidate) LEFT JOIN offline_packages p USING(candidate) JOIN candidates c ON c.id=d.candidate
 WHERE d.status='accepted' AND c.status='approved' AND o.scope=? AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=c.id AND e.action='staged-import')
 AND NOT EXISTS(SELECT 1 FROM preview_decisions v WHERE v.candidate=c.id AND v.decision<>'keep')
 ORDER BY d.at DESC`, a.receiver.cloud.scope())
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []cloudReceipt
	for rows.Next() {
		var r cloudReceipt
		if e = rows.Scan(&r.ID, &r.Code, &r.Target, &r.Folder, &r.Name, &r.Task, &r.Video, &r.Total); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func sortedCloud(v []cloudFile) []cloudFile {
	sort.Slice(v, func(i, j int) bool { return v[i].Name < v[j].Name })
	return v
}
func (a *cloudOrganizer) preview(ctx context.Context, r cloudReceipt) cloudPreview {
	p := cloudPreview{ID: r.ID, Target: r.Target, Bytes: r.Video, Subtitles: []string{}, Trash: []string{}, Held: []string{}}
	block := func(s string) cloudPreview { p.Blocked = s; return p }
	if !publicCode.MatchString(r.Code) || !video(r.Target) || r.Target != r.Code+strings.ToLower(path.Ext(r.Name)) || !validPackageFolder(r.Name) || r.Video <= 0 || r.Total < r.Video {
		return block("回执身份或大小不符")
	}
	if !a.receiver.completed(ctx, a.db, r.ID) {
		return block("等待下载成功回执")
	}
	var reserved bool
	if a.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM candidate_events WHERE candidate=? AND action='cloud-moving')", r.ID).Scan(&reserved) != nil || reserved {
		return block("已有整理记录，请核对两端，不自动重试")
	}
	p.dir = a.stage
	if r.Folder != "" {
		if !validPackageFolder(r.Folder) {
			return block("包目录无效")
		}
		p.dir = path.Join(a.stage, r.Folder)
	}
	fresh, err := a.fresh(ctx, r.Folder)
	if err != nil {
		return block("暂存刷新失败")
	}
	entries, e := a.ops.list(ctx, p.dir)
	if e != nil {
		return block("暂存目录不可用")
	}
	if !slices.Equal(sortedCloud(fresh), sortedCloud(entries)) {
		return block("整理账号与下载账号目录不一致")
	}
	if r.Folder == "" {
		// 共用根目录只允许处理回执指定的单文件，绝不清理同级文件。
		var single []cloudFile
		for _, f := range entries {
			if f.Name == r.Name {
				single = append(single, f)
			}
		}
		entries = single
	}
	moves, trash, held, e := planCloudFiles(r.Code, r.Name, r.Target, r.Video, r.Total, sortedCloud(entries))
	if e != nil || len(moves) == 0 {
		return block("正片、分段或整包大小待核")
	}
	dest, e := a.ops.list(ctx, a.dest)
	if e != nil {
		return block("正式目录不可用")
	}
	for _, f := range dest {
		if strings.EqualFold(f.Name, r.Code) || privateCloudCode("OpenList", f.Name) == r.Code {
			return block("正式库已有同编号作品")
		}
		for _, m := range moves {
			if strings.EqualFold(m.To, f.Name) {
				return block("目标文件已存在")
			}
		}
	}
	for _, m := range moves {
		for _, f := range entries {
			if f.Name != m.From && strings.EqualFold(m.To, f.Name) {
				return block("暂存区重命名冲突")
			}
		}
	}
	p.moves = moves
	for _, m := range moves[1:] {
		p.Subtitles = append(p.Subtitles, m.To)
	}
	for _, f := range held {
		p.Held = append(p.Held, f.Name)
	}
	if r.Folder != "" && len(held) == 0 {
		p.discard = trash
		for _, f := range trash {
			p.Trash = append(p.Trash, f.Name)
		}
	}
	raw, _ := json.Marshal([]any{r, entries, moves, p.Trash, p.Held, a.dest})
	p.Revision = identify("organize", p.dir, string(raw))
	return p
}

func (a *cloudOrganizer) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/cloud-organize" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !privateReview(r) || r.URL.RawQuery != "" || r.URL.ForceQuery || (r.Method != "GET" && !localJSONPost(r)) {
			w.WriteHeader(403)
			return
		}
		if !a.lock.TryLock() {
			w.WriteHeader(429)
			return
		}
		defer a.lock.Unlock()
		ctx := r.Context()
		receipts, e := a.receipts(ctx)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			items := []cloudPreview{}
			for _, q := range receipts {
				items = append(items, a.preview(ctx, q))
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items, "cleanup": a.cleaner.token != ""})
			return
		}
		var body struct {
			Items            []cloudSelection
			Confirm, Cleanup bool
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || !body.Confirm || len(body.Items) < 1 || len(body.Items) > 20 || body.Cleanup && a.cleaner.token == "" {
			w.WriteHeader(400)
			return
		}
		byID := map[int64]cloudReceipt{}
		for _, q := range receipts {
			byID[q.ID] = q
		}
		seen := map[int64]bool{}
		for _, v := range body.Items {
			if seen[v.ID] || v.ID <= 0 || !catalogID.MatchString(v.Revision) {
				w.WriteHeader(400)
				return
			}
			seen[v.ID] = true
		}
		var results []cloudResult
		imported := false
		for _, v := range body.Items {
			if ctx.Err() != nil {
				break
			}
			result := cloudResult{ID: v.ID, Message: "回执已变化，请刷新"}
			if q, ok := byID[v.ID]; ok {
				result = a.publish(ctx, q, v.Revision, body.Cleanup)
			}
			results = append(results, result)
			imported = imported || result.Imported
		}
		if imported && !a.refresh() {
			for i, v := range results {
				if v.Imported {
					results[i].Message += "，请手动刷新片库"
				}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"results": results})
	})
}

func (a *cloudOrganizer) publish(ctx context.Context, r cloudReceipt, revision string, cleanup bool) cloudResult {
	result := cloudResult{ID: r.ID}
	fail := func(s string) cloudResult { result.Message = s; return result }
	p := a.preview(ctx, r)
	if p.Blocked != "" {
		return fail(p.Blocked)
	}
	if p.Revision != revision {
		return fail("文件清单已变化，请重新预览")
	}
	raw, err := a.scrape(ctx, r.Code)
	var doc struct {
		IDs   []string `xml:"id"`
		Title string   `xml:"title"`
	}
	if err != nil || xml.Unmarshal(raw, &doc) != nil || len(doc.IDs) != 1 || !strings.EqualFold(strings.TrimSpace(doc.IDs[0]), r.Code) || strings.TrimSpace(doc.Title) == "" {
		return fail("Javinizer 刮削失败或番号不匹配")
	}
	if _, err = parseCandidateNFO(raw); err != nil {
		return fail("无法解析 NFO")
	}
	// 刮削耗时较长。重新核对包清单、同名目标及成功回执后才占位。
	if a.preview(ctx, r).Revision != revision {
		return fail("刮削期间文件或回执已变化")
	}
	nfo := r.Code + ".nfo"
	if _, e := a.metadata.Lstat(nfo); !os.IsNotExist(e) {
		return fail("本地已有同编号 NFO，待核对")
	}
	res, e := a.db.ExecContext(ctx, `INSERT INTO candidate_events(candidate,action,status,at)
 SELECT c.id,'cloud-moving','approved',? FROM candidates c JOIN dispatch_outbox d ON d.candidate=c.id JOIN offline_receipts o ON o.candidate=c.id
 WHERE c.id=? AND c.code=? AND c.status='approved' AND d.status='accepted' AND d.target=? AND o.task_id=? AND o.scope=?
 AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=c.id AND e.action IN ('staged-import','cloud-moving'))
 AND NOT EXISTS(SELECT 1 FROM preview_decisions v WHERE v.candidate=c.id AND v.decision<>'keep')`, time.Now().UnixMilli(), r.ID, r.Code, r.Target, r.Task, a.receiver.cloud.scope())
	if e != nil {
		return fail("无法登记入库请求")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fail("记录已更新或已执行")
	}
	f, e := a.metadata.OpenFile(nfo, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return fail("NFO 保存失败，未移动，请核对")
	}
	_, e = f.Write(raw)
	syncErr := f.Sync()
	closeErr := f.Close()
	if e != nil || syncErr != nil || closeErr != nil {
		return fail("NFO 写入异常，未移动，请核对")
	}
	// 先移动字幕，最后移动正片。任何结果不明均保留占位，禁止自动重放。
	for i := 1; i <= len(p.moves); i++ {
		m := p.moves[i%len(p.moves)]
		if m.From != m.To && a.ops.rename(ctx, p.dir, m.From, m.To) != nil {
			return fail("改名结果待核，请检查暂存和正式目录")
		}
		if a.ops.move(ctx, p.dir, a.dest, m.To) != nil {
			return fail("移动结果待核，请检查两端，勿重试")
		}
	}
	verified := false
	for attempt := 0; attempt < 5; attempt++ {
		if attempt != 0 {
			select {
			case <-ctx.Done():
				return fail("等待核对交付")
			case <-time.After(time.Second):
			}
		}
		if a.verify(ctx, p) {
			verified = true
			break
		}
	}
	if !verified {
		return fail("移动已受理，交付待核，未清理")
	}
	if _, err = a.db.ExecContext(ctx, "INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'staged-import','approved',?)", r.ID, time.Now().UnixMilli()); err != nil {
		return fail("云端已移动，入库登记待核")
	}
	result.Imported = true
	result.Message = "已入库并保存 NFO"
	if !cleanup || len(p.discard) == 0 {
		return result
	}
	if !a.probe(ctx, p.moves[0]) {
		result.Message += "，正式库分段读取未通过，未清理"
	} else if !a.clean(ctx, p, r.Folder) {
		result.Message += "，清理未确认，请核对原目录"
	} else {
		result.Message += "，已核对推广文件移除结果"
	}
	return result
}

func (a *cloudOrganizer) verify(ctx context.Context, p cloudPreview) bool {
	left, err := a.ops.list(ctx, p.dir)
	if err != nil {
		return false
	}
	for _, m := range p.moves {
		for _, f := range left {
			if strings.EqualFold(f.Name, m.From) || strings.EqualFold(f.Name, m.To) {
				return false
			}
		}
		if !a.ops.readable(ctx, a.dest, m.To, m.Size) {
			return false
		}
	}
	return true
}
func (a *cloudOrganizer) clean(ctx context.Context, p cloudPreview, folder string) bool {
	if a.cleaner.token == "" || !validPackageFolder(folder) || len(p.Held) != 0 || len(p.discard) == 0 {
		return false
	}
	fresh, e := a.fresh(ctx, folder)
	if e != nil || !slices.Equal(sortedCloud(fresh), sortedCloud(p.discard)) {
		return false
	}
	dir := "/" + folder
	entries, err := a.cleaner.list(ctx, dir)
	if err != nil || len(entries) != len(p.discard) {
		return false
	}
	names := []string{}
	sortedCloud(p.discard)
	for i, f := range sortedCloud(entries) {
		if f != p.discard[i] || f.Dir {
			return false
		}
		names = append(names, f.Name)
	}
	if a.cleaner.remove(ctx, dir, names) != nil {
		return false
	}
	after, err := a.cleaner.list(ctx, dir)
	return err == nil && len(after) == 0
}

func (a *cloudOrganizer) fresh(ctx context.Context, folder string) ([]cloudFile, error) {
	s := a.receiver.cloud
	var entries []cloudFile
	_, err := remoteEntries(ctx, s.base, path.Join(s.dir, folder), a.receiver.writeToken, nil, false, true, nil, func(name string, n int64, dir bool) { entries = append(entries, cloudFile{name, n, dir}) })
	return entries, err
}

// 只通过正式库已有的签名播放入口试读，不向文件链接转发整理凭据。
func (a *cloudOrganizer) probe(ctx context.Context, m cloudMove) bool {
	s := a.library
	if s == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var stream string
	id := identify("OpenList", s.base+s.dir, m.To)
	_, err := remoteListing(ctx, s.base, s.dir, s.token, nil, false, nil, func(key, url string, _ int64) {
		if key == id {
			stream = url
		}
	})
	if err != nil || stream == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, "GET", stream, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-0/%d", m.Size) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 2))
	return err == nil && len(data) == 1
}
