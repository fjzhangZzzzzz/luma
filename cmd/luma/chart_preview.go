package main

import (
	"golang.org/x/net/html"

	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type chartVersion struct {
	Target    string "json:\"target\""
	Name      string "json:\"deliveredName\""
	Height    int    `json:"height"`
	Subtitles bool   `json:"subtitles"`
	Magnet    string "json:\"magnet\""
}

const bestRatedPage = "https://www.javlibrary.com/cn/vl_bestrated.php"

// 从同一响应导入候选和查询版本，不向版本源提交库内其他作品。
func refreshChart(ctx context.Context, db *sql.DB, base, cache string) error {
	if cache != "" {
		data, e := javMasterFeed(cache, time.Now())
		if e != nil {
			return e
		}
		return applyRatedFeed(db, base, data, true)
	}
	return fetchValidatedDocument(ctx, bestRatedPage, []string{"text/html"}, func(raw []byte) error {
		return applyChart(db, base, raw)
	}, true)
}
func applyChart(db *sql.DB, base string, raw []byte) error {
	data, err := listingJSON(raw)
	if err != nil {
		return err
	}
	return applyRatedFeed(db, base, data, false)
}
func applyRatedFeed(db *sql.DB, base string, data []byte, ranked bool) error {
	if initQueue(db) != nil || importFeed(db, data) != nil {
		return errCandidate
	}
	if base == "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "luma-chart-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	dest := filepath.Join(dir, "versions.json")
	if queryChart(data, base, dest, ranked, db) != nil {
		return discoveryIssue("versions")
	}
	if _, e := os.Stat(dest); os.IsNotExist(e) {
		return nil
	}
	return previewOfflineInventory(db, dest)
}
func localBus(base string) bool {
	u, e := url.Parse(base)
	return e == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && base == "http://"+u.Host
}

func chartPreview(file, base, dest string) error {
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if e != nil || len(b) > 4<<20 {
		return errCandidate
	}
	data, e := listingJSON(b)
	if e != nil {
		return e
	}
	if strings.HasPrefix(base, "html:") {
		return savedVersions(data, strings.TrimPrefix(base, "html:"), dest)
	}
	return queryChart(data, base, dest, false, nil)
}
func queryChart(data []byte, base, dest string, ranked bool, db *sql.DB) error {
	if !localBus(base) {
		return errCandidate
	}
	var cards []feedCandidate
	if json.Unmarshal(data, &cards) != nil {
		return errCandidate
	}
	code := ""
	for _, v := range cards {
		if ranked || len(v.Ratings) > 0 && v.Ratings[0].Score > 0 {
			code = v.Code
			break
		}
	}
	if code == "" || planCode(code) != code {
		return errCandidate
	}
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, out any) error {
		r, e := client.Get(base + "/api/" + path)
		if e != nil {
			return errCandidate
		}
		defer r.Body.Close()
		raw, e := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
		if e != nil || r.StatusCode != 200 || len(raw) > 1<<20 {
			return errCandidate
		}
		return json.Unmarshal(raw, out)
	}
	var movie struct {
		ID, Title string
		Gid, Uc   json.Number
	}
	if get("movies/"+code, &movie) != nil || !strings.EqualFold(movie.ID, code) || !regexp.MustCompile("^[0-9]{1,20}$").MatchString(movie.Gid.String()) || (movie.Uc != "0" && movie.Uc != "1") {
		return errCandidate
	}
	// 上游 id 来自请求参数。以页面标题独立核对作品，拒绝跳转和混合结果。
	detail, ok := syndicationCandidate(movie.Title, candidateFeatures{})
	if !ok || detail.Code != code {
		return errCandidate
	}
	var rows []busRow
	if get("magnets/"+code+"?gid="+movie.Gid.String()+"&uc="+movie.Uc.String(), &rows) != nil {
		return errCandidate
	}
	if db != nil {
		if err := busHints(db, code, rows); err != nil {
			return err
		}
	}
	return writeChartVersions(code, len(cards), rows, dest, db != nil)
}

type busRow struct {
	Title, Link, Size string
	IsHD, HasSubtitle bool
}

var busSize = regexp.MustCompile(`(?i)^[0-9]{1,6}([.][0-9]{1,3})? ?[KMGT]i?B$`)

// 标题、高清标签和容量均为索引线索，不能直接作为文件或额度依据。
func busHints(db *sql.DB, code string, rows []busRow) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(hintsDDL); e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM temp.index_hints WHERE source LIKE 'JAVBus%' AND code=?", code); e != nil {
		return e
	}
	seen := map[string]bool{}
	for _, v := range rows {
		h := magnetHash(v.Link)
		if h == "" || seen[h] {
			continue
		}

		source := "JAVBus"
		if v.IsHD {
			source += " · 高清标记"
		}
		if v.HasSubtitle {
			source += " · 字幕语言待核"
		}
		size := strings.TrimSpace(v.Size)
		if !busSize.MatchString(size) {
			size = ""
		}
		height := 0
		if item, ok := syndicationCandidate(v.Title, candidateFeatures{}); ok {
			if item.Code != code {
				continue
			}
			height = item.Height
		} else if feedCode.MatchString(v.Title) {
			continue
		}
		seen[h] = true
		if _, e = tx.Exec("INSERT OR IGNORE INTO temp.index_hints(code,height,subtitles,package_bytes,approx,source,checked) VALUES(?,?,0,0,?,?,unixepoch())", code, height, size, source); e != nil {
			return e
		}
	}
	if len(seen) == 0 {
		return errCandidate
	}
	return tx.Commit()
}

func writeChartVersions(code string, total int, rows []busRow, dest string, hintsOnlyOK bool) error {
	var versions []chartVersion
	seen := map[string]bool{}
	for _, v := range rows {
		h := magnetHash(v.Link)
		name := strings.TrimSpace(v.Title)
		ext := strings.ToLower(filepath.Ext(name))
		if h == "" || seen[h] || seen[strings.ToLower(name)] || !video(name) || !validRemoteSegment(name) || !validSTRMPath(name) || strings.HasPrefix(name, ".") || planCode(strings.TrimSuffix(name, filepath.Ext(name))) != code {
			continue
		}
		seen[h] = true
		seen[strings.ToLower(name)] = true
		versions = append(versions, chartVersion{Target: code + ext, Name: name, Magnet: "magnet:?xt=urn:btih:" + h})
	}
	fmt.Printf("榜单 %d 条，查询 1 条，返回 %d 个版本，文件名可核对 %d 个\n", total, len(rows), len(versions))
	if len(versions) == 0 && hintsOnlyOK {
		return nil
	}
	if len(versions) == 0 {
		return errCandidate
	}
	out, e := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	e = json.NewEncoder(out).Encode(versions)
	if out.Close() != nil {
		return errCandidate
	}
	return e
}

// 只读取浏览器已渲染的链接文本和磁力标识，不运行脚本或跟随网页地址。
func savedVersions(data []byte, file, dest string) error {
	var cards []feedCandidate
	if json.Unmarshal(data, &cards) != nil {
		return errCandidate
	}
	rated := map[string]bool{}
	for _, v := range cards {
		if len(v.Ratings) > 0 && v.Ratings[0].Score > 0 {
			rated[v.Code] = true
		}
	}
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	stat, e := f.Stat()
	if e != nil || !stat.Mode().IsRegular() || stat.Size() > 4<<20 {
		return errCandidate
	}
	z := html.NewTokenizer(io.LimitReader(f, 4<<20))
	z.SetMaxBuf(128 << 10)
	var link, code string
	var title strings.Builder
	var rows []busRow
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if z.Err() != io.EOF {
				return errCandidate
			}
			break
		}
		if kind == html.TextToken && link != "" {
			if title.Len() < 1024 {
				title.Write(z.Text())
			}
			continue
		}
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		tag, more := z.TagName()
		if string(tag) != "a" {
			continue
		}
		if kind == html.StartTagToken {
			title.Reset()
			link = ""
			for more {
				k, v, next := z.TagAttr()
				more = next
				if string(k) == "href" && strings.HasPrefix(string(v), "magnet:?") {
					link = string(v)
				}
			}
		} else if link != "" {
			name := strings.TrimSpace(title.String())
			id := planCode(strings.TrimSuffix(name, filepath.Ext(name)))
			if rated[id] && video(name) && magnetHash(link) != "" {
				if code != "" && code != id {
					return errCandidate
				}
				code = id
				rows = append(rows, busRow{Title: name, Link: link})
			}
			link = ""
		}
	}
	if code == "" {
		return errCandidate
	}
	return writeChartVersions(code, len(cards), rows, dest, false)
}

// 复用 JavMaster 的公开高评榜缓存。仅使用原始顺序，禁止把名次折算为评分。
func javMasterFeed(path string, now time.Time) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return nil, errCandidate
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errCandidate
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	var snap struct {
		Updated int64
		Items   []struct{ Vid, URL, Code, Title string }
	}
	if e != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &snap) != nil || len(snap.Items) == 0 || len(snap.Items) > 20 || snap.Updated > now.Unix() || snap.Updated < now.Add(-24*time.Hour).Unix() {
		return nil, errCandidate
	}
	var items []feedCandidate
	vid := regexp.MustCompile("^[A-Za-z0-9]{1,64}$")
	for _, row := range snap.Items {
		if !vid.MatchString(row.Vid) || (row.URL != "https://www.javlibrary.com/cn/?v="+row.Vid && row.URL != "https://www.javlibrary.com/cn/"+row.Vid+".html") {
			return nil, errCandidate
		}
		fields := map[string]*strings.Builder{"id": {}, "title": {}}
		fields["id"].WriteString(row.Code)
		fields["title"].WriteString(row.Title)
		if item, ok := (listingCard{fields: fields}).candidate(); ok {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return nil, errCandidate
	}
	return json.Marshal(items)
}
