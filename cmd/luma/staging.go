package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type previewSource struct {
	completed        func(context.Context, *sql.DB, int64) bool
	scraper          *javScraper
	root             *os.Root
	base, dir, token string
}

func (s *previewSource) valid(base, dir string) bool {
	u, err := url.Parse(s.base)
	if err != nil || !validSTRMOrigin(s.base) || (u.Scheme != "https" && u.Hostname() != "127.0.0.1") || strings.TrimSpace(s.token) == "" || !strings.HasPrefix(s.dir, "/") || s.dir == "/" || !validSTRMPath(s.dir) {
		return false
	}
	if strings.EqualFold(s.base, base) {
		a, b := strings.ToLower(s.dir)+"/", strings.TrimSuffix(strings.ToLower(dir), "/")+"/"
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			return false
		}
	}
	return true
}

// 快照只在本次请求内有效。签名播放链接不得写入 SQLite 或 JSON。
func (s *previewSource) snapshot(ctx context.Context, db *sql.DB, candidate int64, observe ...func(string, string, int64)) (map[string]item, error) {
	return s.checkedSnapshot(ctx, db, candidate, nil, observe...)
}
func validPackageFolder(name string) bool {
	return validRemoteSegment(name) && validSTRMPath(name) && !strings.HasPrefix(name, ".") && !strings.Contains(name, ":") && strings.TrimSpace(name) == name
}
func (s *previewSource) checkedSnapshot(ctx context.Context, db *sql.DB, candidate int64, mismatches map[string]bool, observe ...func(string, string, int64)) (map[string]item, error) {
	if s == nil || s.root != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sizes := map[string]int64{}
	observe = append(observe, func(id, _ string, n int64) { sizes[id] = n })
	dirs := map[string]bool{}
	files, err := remoteListing(ctx, s.base, s.dir, s.token, func(name string) error {
		if validPackageFolder(name) {
			dirs[name] = true
		}
		return nil
	}, true, nil, observe...)
	if err != nil {
		return nil, err
	}
	result := make(map[string]item, len(files))
	for _, f := range files {
		result[f.Name] = f
	}

	// 有些 115 任务会把单个文件放在同名目录中交付。
	// 只检查匹配且已接受的回执，不遍历其他云端文件夹。
	rows, err := db.QueryContext(ctx, `SELECT o.filename,coalesce(z.expected,0),coalesce(p.folder,''),coalesce(p.video_bytes,0) FROM offline_receipts o LEFT JOIN offline_packages p USING(candidate) JOIN dispatch_outbox d USING(candidate) LEFT JOIN offline_sizes z USING(candidate)
 JOIN candidates c ON c.id=o.candidate WHERE o.scope=? AND d.status='accepted' AND c.status='approved'
 AND (?=0 OR o.candidate=?) AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=o.candidate AND e.action='staged-import')`, s.scope(), candidate, candidate)
	if err != nil {
		return nil, err
	}
	expected := map[string]int64{}
	var names []string
	folders := map[string]string{}
	totals := map[string]int64{}
	for rows.Next() {
		var name, folder string
		var size, videoBytes int64
		if err = rows.Scan(&name, &size, &folder, &videoBytes); err != nil {
			rows.Close()
			return nil, err
		}
		if folder != "" {
			// 有目录回执时拒绝同名根文件，且不得沿用新清单的预期。
			delete(result, name)
			if !validPackageFolder(folder) || !dirs[folder] || videoBytes <= 0 || videoBytes > size {
				continue
			}
			expected[name] = videoBytes
			folders[name] = folder
			totals[name] = size
			names = append(names, name)
			continue
		}
		expected[name] = size
		if dirs[name] && video(name) {
			names = append(names, name)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, name := range names {
		seen := map[string]bool{}
		folder := folders[name]
		packaged := folder != ""
		if !packaged {
			folder = name
		}
		var total, clips int64
		valid := true
		children, err := remoteEntries(ctx, s.base, s.dir+"/"+folder, s.token, nil, true, false, seen, func(child string, size int64, dir bool) {
			if dir || !validRemoteSegment(child) || size < 0 || size > (1<<53-1)-total {
				valid = false
				return
			}
			if child != name && promotionalClip(child, size) {
				clips += size
			} else if child != name && !packageAttachment(child) {
				valid = false
			}
			total += size
		}, observe...)
		if err != nil {
			return nil, err
		}
		if packaged && clips > 0 {
			var main []item
			for _, child := range children {
				if child.Name == name {
					main = append(main, child)
				}
			}
			children = main
		}
		if packaged && (!valid || clips > expected[name]/20 || total != totals[name] || len(children) != 1 || children[0].Name != name) {
			if mismatches != nil {
				mismatches[name] = true
			}
			continue
		}
		if (packaged || len(seen) == 1) && len(children) == 1 && children[0].Name == name {
			result[name] = children[0]
		}
	}
	// 暂存文件按回执声明核对，重启后也不得用新清单覆盖旧任务的预期。
	for name, want := range expected {
		if f, ok := result[name]; ok && want > 0 && sizes[f.ID] != want {
			delete(result, name)
			if mismatches != nil {
				mismatches[name] = true
			}
		}
	}
	return result, nil
}

func (s *previewSource) identity(files map[string]item, name string) (string, bool) {
	if s.root != nil {
		return stagingID(s.root, name)
	}
	f, ok := files[name]
	return f.ID, ok
}

type stagedMedia struct {
	MediaID string `json:"mediaId"`
	previewDecision
}

func openStaging(dir string, libraries ...string) (*os.Root, error) {
	resolve := func(p string) (string, error) {
		a, e := filepath.Abs(p)
		if e != nil {
			return "", e
		}
		return filepath.EvalSymlinks(a)
	}
	stage, e := resolve(dir)
	if e != nil {
		return nil, e
	}
	contains := func(a, b string) bool {
		rel, err := filepath.Rel(a, b)
		return err == nil && filepath.IsLocal(rel)
	}
	for _, library := range libraries {
		if library == "" {
			continue
		}
		other, err := resolve(library)
		if err != nil || contains(stage, other) || contains(other, stage) {
			return nil, os.ErrInvalid
		}
	}
	return os.OpenRoot(stage)
}

func stagedInfo(root *os.Root, name string) (os.FileInfo, string) {
	if !video(name) || strings.HasPrefix(name, ".") || !filepath.IsLocal(name) {
		return nil, ""
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, ""
	}
	stamp := fmt.Sprintf("%s/%d/%d", root.Name(), st.Size(), st.ModTime().UnixNano())
	return st, identify("Staging", stamp, name)
}
func stagingID(root *os.Root, name string) (string, bool) {
	st, id := stagedInfo(root, name)
	return id, st != nil
}

// 分离设备和 TLS 处理器后，仅在回环 Web 监听器上安装。
func registerStaging(mux *http.ServeMux, db *sql.DB, source *previewSource) {
	mux.HandleFunc("POST /api/v1/staging/decision", decidePreview(db, source))
	mux.HandleFunc("GET /api/v1/staging/{candidate}/{media}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		if !localAdminRequest(r) {
			w.WriteHeader(403)
			return
		}
		serveStagedFile(w, r, db, source)
	})
}

func registerStagedFacts(mux *http.ServeMux, db *sql.DB, source *previewSource, ffmpeg string) {
	mux.HandleFunc("GET /api/v1/staging-facts/{candidate}/{media}", func(w http.ResponseWriter, r *http.Request) {
		id, media := r.PathValue("candidate"), r.PathValue("media")
		probeFacts(w, r, func(dst http.ResponseWriter, clean *http.Request) {
			clean.SetPathValue("candidate", id)
			clean.SetPathValue("media", media)
			serveStagedFile(dst, clean, db, source)
		}, ffmpeg)
	})
}

// 试看和核对使用同一份回执及文件身份检查。
func serveStagedFile(w http.ResponseWriter, r *http.Request, db *sql.DB, source *previewSource) {
	id, err := strconv.ParseInt(r.PathValue("candidate"), 10, 64)
	if err != nil || id <= 0 {
		w.WriteHeader(404)
		return
	}
	var name string
	err = db.QueryRowContext(r.Context(), `SELECT t.filename FROM dispatch_outbox d JOIN staged_targets t ON t.candidate=d.candidate JOIN candidates c ON c.id=d.candidate
 WHERE (t.scope='' OR t.scope=?) AND d.candidate=? AND c.status='approved' AND d.status='accepted' AND NOT EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=d.candidate AND e.action='staged-import')`, source.scope(), id).Scan(&name)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	root := source.root
	if root == nil {
		files, e := source.snapshot(r.Context(), db, id)
		if e != nil {
			w.WriteHeader(502)
			return
		}
		f, ok := files[name]
		if !ok || f.ID != r.PathValue("media") {
			w.WriteHeader(404)
			return
		}
		f.open(w, r)
		return
	}
	info, key := stagedInfo(root, name)
	if info == nil || key != r.PathValue("media") {
		w.WriteHeader(404)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
		w.WriteHeader(409)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		w.Header().Set("Content-Type", "video/mp4")
	case ".webm":
		w.Header().Set("Content-Type", "video/webm")
	case ".mkv":
		w.Header().Set("Content-Type", "video/x-matroska")
	case ".mov":
		w.Header().Set("Content-Type", "video/quicktime")
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// 只排除名称明确且占比很低的附带短片。识别结果不授予删除权限。
func promotionalClip(name string, size int64) bool {
	if !video(name) || size <= 0 || size > 64<<20 {
		return false
	}
	switch strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name))) {
	case "sample", "trailer", "promo", "promotion", "广告", "推广", "样片", "预告片":
		return true
	}
	return false
}

func packageAttachment(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".url", ".jpg", ".jpeg", ".png", ".webp", ".txt", ".nfo", ".srt", ".ass", ".ssa", ".vtt", ".sub":
		return true
	}
	return false
}
