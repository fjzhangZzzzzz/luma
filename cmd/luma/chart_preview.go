package main

import (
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

// 只查询保存的公开榜单首个有评分条目，不读取私人收藏或数据库。
func chartPreview(file, base, dest string) error {
	u, e := url.Parse(base)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || base != "http://"+u.Host {
		return errCandidate
	}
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
	var cards []feedCandidate
	if json.Unmarshal(data, &cards) != nil {
		return errCandidate
	}
	code := ""
	for _, v := range cards {
		if len(v.Ratings) > 0 && v.Ratings[0].Score > 0 {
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
		ID      string
		Gid, Uc json.Number
	}
	if get("movies/"+code, &movie) != nil || !strings.EqualFold(movie.ID, code) || !regexp.MustCompile("^[0-9]{1,20}$").MatchString(movie.Gid.String()) || (movie.Uc != "0" && movie.Uc != "1") {
		return errCandidate
	}
	var rows []struct{ Title, Link string }
	if get("magnets/"+code+"?gid="+movie.Gid.String()+"&uc="+movie.Uc.String(), &rows) != nil {
		return errCandidate
	}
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
	fmt.Printf("榜单 %d 条，查询 1 条，返回 %d 个版本，文件名可核对 %d 个\n", len(cards), len(rows), len(versions))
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
