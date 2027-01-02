package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
)

const catalogLimit = 16 << 20

var catalogID = regexp.MustCompile("^[0-9a-f]{64}$")
var invalidCatalog = errors.New("invalid offline catalog")

type catalogRow struct {
	Ratings         candidateRatings
	MovieKeys       map[string]string
	Series          string
	Season, Episode int
	ID              string
	Title           string
	Plot            string
	Year            json.RawMessage
	Actors          []string
	Genres          []string
}

func enrichCatalog(items []item, root string) error {
	return applyCatalog(items, root, false)
}

func privateCloudCatalog(items []item, root string) error {
	if root == "" {
		return nil
	}
	if reserved, err := privatePath(root); err != nil || !reserved {
		return invalidCatalog
	}
	return applyCatalog(items, root, true)
}

func applyCatalog(items []item, root string, private bool) error {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return invalidCatalog
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil {
		return invalidCatalog
	}
	dec := json.NewDecoder(bytes.NewReader(sidecar(dir, "catalog.json", catalogLimit)))
	dec.DisallowUnknownFields()
	var rows []catalogRow
	if dec.Decode(&rows) != nil || rows == nil || dec.Decode(new(any)) != io.EOF {
		return invalidCatalog
	}
	// 修改任何条目前先验证完整快照。未匹配的行不产生影响。
	byID := make(map[string]catalogRow, len(rows))
	years := make(map[string]string)
	for _, row := range rows {
		if _, dup := byID[row.ID]; dup || row.Season < 0 || row.Episode < 0 || !catalogID.MatchString(row.ID) {
			return invalidCatalog
		}
		if private {
			f := candidateFeatures{Actors: row.Actors, Genres: row.Genres, Plot: row.Plot, Ratings: row.Ratings}
			if row.Series != "" || row.Season != 0 || row.Episode != 0 || len(row.MovieKeys) > 0 || !f.valid() {
				return invalidCatalog
			}
		} else if row.Ratings != nil {
			return invalidCatalog
		}
		for provider, key := range row.MovieKeys {
			if (provider != "imdb" && provider != "tmdb") || !catalogID.MatchString(key) || row.Series != "" || row.Season != 0 || row.Episode != 0 {
				return invalidCatalog
			}
		}
		var year string
		if len(row.Year) > 0 && json.Unmarshal(row.Year, &year) != nil {
			var n int
			if json.Unmarshal(row.Year, &n) != nil || n < 0 || n > 9999 {
				return invalidCatalog
			}
			year = string(row.Year)
		}
		years[row.ID] = year
		byID[row.ID] = row
	}
	for i := range items {
		x := &items[i]
		row, ok := byID[x.ID]
		if private && !ok && x.Source == "OpenList" {
			code := privateCloudCode(x.Source, x.Name)
			if code != "" && x.Name == code+path.Ext(x.Name) {
				raw := sidecar(dir, code+".nfo", maxCandidateNFOBytes)
				if len(raw) > 0 {
					var m struct {
						IDs   []string `xml:"id"`
						Title string   `xml:"title"`
					}
					f, e := parseCandidateNFO(raw)
					if e == nil && xml.Unmarshal(raw, &m) == nil && len(m.IDs) == 1 && strings.EqualFold(strings.TrimSpace(m.IDs[0]), code) && strings.TrimSpace(m.Title) != "" {
						row = catalogRow{ID: x.ID, Title: m.Title, Actors: f.Actors, Genres: f.Genres, Plot: f.Plot, Ratings: f.Ratings}
						ok = true
					}
				}
			}
		}
		if !ok || (private && x.Source != "OpenList") || (!private && x.Source != "STRM") {
			continue
		}
		m := &x.details
		if private {
			// 伴随文件只描述已有文件，不能作为批准或获取记录。
			m.PrivateRatings = row.Ratings
			m.PrivateCode = privateCloudCode(x.Source, x.Name)
		}
		m.movieKeys = row.MovieKeys
		m.Series, m.Season, m.Episode = row.Series, row.Season, row.Episode
		if row.Title != "" {
			m.Title = row.Title
		}
		if row.Plot != "" {
			m.Plot = row.Plot
		}
		if year := years[x.ID]; year != "" {
			m.Year = year
		}
		if row.Actors != nil {
			m.Actors = row.Actors
		}
		if row.Genres != nil {
			m.Genres = row.Genres
		}
		for _, kind := range []string{"poster", "backdrop"} {
			file := x.ID + "-" + kind + ".jpg"
			stat, e := dir.Lstat(file)
			if e != nil || !stat.Mode().IsRegular() || stat.Size() > 8<<20 {
				continue
			}
			route := "/api/v1/" + kind + "/" + x.ID
			serve := catalogImage(root, info, file)
			if kind == "poster" {
				m.Poster = route
				x.poster = serve
			} else {
				m.Backdrop = route
				m.background = serve
			}
		}
	}
	return nil
}

func catalogImage(root string, original os.FileInfo, file string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dir, err := os.OpenRoot(root)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer dir.Close()
		info, err := dir.Stat(".")
		if err != nil || !os.SameFile(original, info) {
			http.NotFound(w, r)
			return
		}
		b := sidecar(dir, file, 8<<20)
		if http.DetectContentType(b) != "image/jpeg" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=300")
		w.Write(b)
	}
}
