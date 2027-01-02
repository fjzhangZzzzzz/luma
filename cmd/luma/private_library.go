package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const privateFolder = ".luma-private"

var errPrivateScope = errors.New("incompatible library scope")

// 常规递归扫描会跳过保留目录。显式指定的根目录若位于其中也须拒绝，
// 包括通过符号链接指向其中的路径。
func privatePath(name string) (bool, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return false, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false, err
	}
	for _, p := range []string{abs, resolved} {
		for {
			if strings.EqualFold(filepath.Base(p), privateFolder) {
				return true, nil
			}
			parent := filepath.Dir(p)
			if parent == p {
				break
			}
			p = parent
		}
	}
	return false, nil
}

func validPrivateRoot(folder, db string) bool {
	if !filepath.IsAbs(folder) || !filepath.IsAbs(db) || strings.ContainsAny(db, "?#") {
		return false
	}
	dir, err := filepath.EvalSymlinks(folder)
	return err == nil && filepath.Base(dir) == privateFolder && filepath.Base(filepath.Clean(folder)) == privateFolder
}

// 在建立媒体库索引的同一事务内检查绑定关系。
// 恢复后的私有数据库不能在下次运行时变成家庭数据库。
func checkLibraryScope(tx *sql.Tx, private bool) error {
	var marked, used bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='private_library'),
 EXISTS(SELECT 1 FROM sqlite_master WHERE name NOT LIKE 'sqlite_%')`).Scan(&marked, &used); err != nil {
		return err
	}
	if marked == private {
		return nil
	}
	if !private || used {
		return errPrivateScope
	}
	_, err := tx.Exec("CREATE TABLE private_library(id INTEGER PRIMARY KEY)")
	return err
}

// 完成常规目录翻译后，只为专用目录补充信息。
// 候选文本不占用网络翻译额度。
func privateImportDetails(db *sql.DB, items []item, endpoint, model string, covers *os.Root) error {
	if err := initQueue(db); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkLibraryScope(tx, true); err != nil {
		return err
	}
	if err = matchPrivateCloud(tx, items); err != nil {
		return err
	}
	if err = fillImportEvidence(tx, items, privatePoster(covers)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err := translateCatalog(context.Background(), db, items, endpoint, model, "", 0); err != nil {
		log.Print("Private translation cache unavailable; keeping original plots")
	}
	return nil
}

func privateLibraryUI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localAdminRequest(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/v1/library" {
			w.Header().Set("X-Luma-Private", "1")
		}
		next.ServeHTTP(w, r)
	})
}

// 私有会话使用独立的密码、Cookie 名称和会话表。
// 不提供明文回退，也不创建第二个监听器。
func privateWeb(next http.Handler, addr, password string) (http.Handler, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return nil, errPrivateScope
	}
	h, err := authenticatedWeb(privateLibraryUI(next), addr, password)
	if err != nil {
		return nil, err
	}
	a := h.(*webAccess)
	a.private = true
	a.cookie = "__Host-luma-private-" + port
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(peer).IsLoopback() {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Permissions-Policy", "picture-in-picture=(), display-capture=()")
		a.ServeHTTP(w, r)
	}), nil
}

// 嵌套文件夹须显式启用。签名流只保留在内存中。
func (s *previewSource) libraryItems(recursive bool) ([]item, error) {
	if recursive {
		return remoteTree(s.base, s.dir, s.token)
	}
	rows, err := remote(s.base, s.dir, s.token)
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		if !validRemoteSegment(v.Name) {
			return nil, unavailable
		}
	}
	return rows, nil
}

func privateCloudCode(source, name string) string {
	if source != "OpenList" && source != archivePreview {
		return ""
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	v, ok := syndicationCandidate(stem, candidateFeatures{})
	if !ok {
		return ""
	}
	return v.Code
}

const privateScorePattern = `([0-9](?:\.[0-9]+)?|10(?:\.0+)?)`

var privateScorePrefix = regexp.MustCompile(`^\[` + privateScorePattern + `(?: ` + privateScorePattern + `)?\] (` + feedCode.String() + `)`)

// 这些展示提示不参与候选资格判定。
func privateFilenameRatings(name, code string) []candidateRating {
	m := privateScorePrefix.FindStringSubmatch(name)
	if m == nil || !strings.EqualFold(m[3], code) {
		return nil
	}
	var out []candidateRating
	for i, source := range []string{"JAVLibrary", "JAVBus"} {
		if m[i+1] == "" {
			break
		}
		score, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil || score <= 0 || score > 10 {
			return nil
		}
		out = append(out, candidateRating{Source: source, Score: score})
	}
	return out
}

// 文件名唯一匹配时只提供播放功能，不能据此确认交付、
// 更改审批结果或生成导入依据。
func matchPrivateCloud(tx *sql.Tx, items []item) error {
	byCode := map[string]*item{}
	for i := range items {
		x := &items[i]
		code := privateCloudCode(x.Source, x.Name)
		if code == "" {
			continue
		}
		if _, exists := byCode[code]; exists {
			byCode[code] = nil
		} else {
			byCode[code] = x
		}
	}
	if len(byCode) == 0 {
		return nil
	}
	for code, x := range byCode {
		if x != nil {
			x.details.PrivateFilenameRatings = privateFilenameRatings(x.Name, code)
		}
	}
	rows, err := tx.Query(`SELECT c.code,c.title,coalesce(f.features,'{}'),coalesce(d.target,'')
 FROM candidates c LEFT JOIN candidate_features f ON f.candidate=c.id
 LEFT JOIN dispatch_outbox d ON d.candidate=c.id AND d.status='accepted'
 WHERE c.status='pending' OR (c.status='approved' AND d.target IS NOT NULL
 AND EXISTS(SELECT 1 FROM offline_receipts o WHERE o.candidate=c.id)
 AND EXISTS(SELECT 1 FROM candidate_events e WHERE e.candidate=c.id AND e.action='staged-import'))`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var code, title, raw, target string
		if err := rows.Scan(&code, &title, &raw, &target); err != nil {
			return err
		}
		x := byCode[code]
		if x == nil {
			continue
		}
		var f candidateFeatures
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return err
		}
		// 已入库的作品沿用刮削资料，只按确认过的正式文件补齐缺失来源。
		if target != "" {
			if x.Source != "OpenList" || x.Name != target {
				continue
			}
			m := &x.details
			m.PrivateCode = code
			for _, rating := range f.Ratings {
				found := false
				for _, old := range m.PrivateRatings {
					if strings.EqualFold(old.Source, rating.Source) {
						found = true
						break
					}
				}
				if !found {
					m.PrivateRatings = append(m.PrivateRatings, rating)
				}
			}
			if m.Plot == "" {
				m.Plot = f.Plot
			}
			if len(m.Genres) == 0 {
				m.Genres = f.Genres
			}
			if len(m.Actors) == 0 {
				m.Actors = f.Actors
			}
			if m.Title == "" {
				m.Title = title
			}
			continue
		}
		x.details.PrivateCode = code
		if len(f.Ratings) > 0 {
			x.details.PrivateRatings = f.Ratings
		}
		if title == "" {
			title = x.details.Title
		}
		if title == "" {
			title = code
		}
		x.details.Title = title
		if len(f.Actors) > 0 {
			x.details.Actors = f.Actors
		}
		if len(f.Genres) > 0 {
			x.details.Genres = f.Genres
		}
		if f.Plot != "" {
			x.details.Plot = f.Plot
		}
	}
	return rows.Err()
}

const archivePreview = "归档试看"

// 归档只列一层。重复编号、已有正片、非待审作品均不开放归档流。
func (s *previewSource) withArchive(db *sql.DB, primary []item) ([]item, error) {
	if s == nil {
		return primary, nil
	}
	if err := initQueue(db); err != nil {
		return nil, err
	}
	archive, err := s.libraryItems(false)
	if err != nil {
		return nil, err
	}
	return archiveMatches(db, primary, archive)
}
func archiveMatches(db *sql.DB, primary, archive []item) ([]item, error) {
	rows, err := db.Query("SELECT code FROM candidates WHERE status='pending'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allowed := map[string]bool{}
	for rows.Next() {
		var c string
		if err = rows.Scan(&c); err != nil {
			return nil, err
		}
		allowed[c] = true
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, x := range primary {
		delete(allowed, privateCloudCode(x.Source, x.Name))
		delete(allowed, planCode(strings.TrimSuffix(x.Name, filepath.Ext(x.Name))))
		delete(allowed, x.details.PrivateCode)
	}
	counts := map[string]int{}
	for _, x := range archive {
		counts[privateCloudCode(x.Source, x.Name)]++
	}
	for _, x := range archive {
		code := privateCloudCode(x.Source, x.Name)
		if code != "" && allowed[code] && counts[code] == 1 {
			x.Source = archivePreview
			primary = append(primary, x)
		}
	}
	return primary, nil
}
