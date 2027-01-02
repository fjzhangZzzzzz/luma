package main

import (
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
)

type nfoIdentifier struct {
	Provider string `xml:"type,attr"`
	Value    string `xml:",chardata"`
}

type metadata struct {
	movieKeys   map[string]string
	XMLName     xml.Name        `json:"-"`
	Identifiers []nfoIdentifier `xml:"uniqueid" json:"-"`

	matchesImport          func(int64, int64) bool
	PrivateRatings         []candidateRating `xml:"-" json:"privateRatings,omitempty"`
	PrivateFilenameRatings []candidateRating `xml:"-" json:"privateFilenameRatings,omitempty"`
	PrivateCode            string            `xml:"-" json:"privateCode,omitempty"`
	Series                 string            `xml:"-" json:"series,omitempty"`
	Season                 int               `xml:"-" json:"season,omitempty"`
	Episode                int               `xml:"-" json:"episode,omitempty"`
	OriginalPlot           string            `xml:"-" json:"originalPlot,omitempty"`
	Backdrop               string            `xml:"-" json:"backdrop,omitempty"`
	background             http.HandlerFunc
	Title                  string   `xml:"title" json:"title,omitempty"`
	Plot                   string   `xml:"plot" json:"plot,omitempty"`
	Year                   string   `xml:"year" json:"year,omitempty"`
	Actors                 []string `xml:"actor>name" json:"actors,omitempty"`
	Genres                 []string `xml:"genre" json:"genres,omitempty"`
	Poster                 string   `xml:"-" json:"poster,omitempty"`
}

func sidecar(root *os.Root, name string, max int64) []byte {
	info, e := root.Lstat(name)
	if e != nil || !info.Mode().IsRegular() || info.Size() > max {
		return nil
	}
	f, e := root.Open(name)
	if e != nil {
		return nil
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || int64(len(b)) > max {
		return nil
	}
	return b
}

func describe(root *os.Root, x *item, rel string) {
	stem := strings.TrimSuffix(rel, path.Ext(rel))
	var m metadata
	if xml.Unmarshal(sidecar(root, stem+".nfo", 1<<20), &m) == nil {
		x.details = m
	}
	for _, suffix := range []string{"-poster.jpg", "-poster.png", ".jpg", ".png"} {
		name := stem + suffix
		info, e := root.Lstat(name)
		if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
			continue
		}
		x.details.Poster = "/api/v1/poster/" + x.ID
		x.poster = func(w http.ResponseWriter, r *http.Request) {
			b := sidecar(root, name, 8<<20)
			typ := http.DetectContentType(b)
			if typ != "image/jpeg" && typ != "image/png" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", typ)
			w.Write(b)
		}
		break
	}
}

func preview(root *os.Root) ([]item, error) {
	dir, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	files, e := dir.ReadDir(-1)
	if e != nil {
		return nil, e
	}
	var items []item
	for _, f := range files {
		name := f.Name()
		if !strings.EqualFold(path.Ext(name), ".nfo") || !f.Type().IsRegular() {
			continue
		}
		var m metadata
		if xml.Unmarshal(sidecar(root, name, 1<<20), &m) != nil {
			continue
		}
		items = append(items, item{Name: name, Source: "NFO", ID: identify("NFO", root.Name(), name), details: m})
	}
	return items, nil
}

func attachArtwork(root *os.Root, items []item) {
	for i := range items {
		x := &items[i]
		stem := strings.TrimSuffix(x.Name, path.Ext(x.Name))
		for _, kind := range []string{"poster", "backdrop"} {
			name := stem + "-" + kind + ".jpg"
			info, e := root.Lstat(name)
			if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
				continue
			}
			route := "/api/v1/" + kind + "/" + x.ID
			serve := func(w http.ResponseWriter, r *http.Request) {
				b := sidecar(root, name, 8<<20)
				if http.DetectContentType(b) != "image/jpeg" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("Cache-Control", "private, max-age=300")
				w.Write(b)
			}
			if kind == "poster" {
				x.details.Poster = route
				x.poster = serve
			} else {
				x.details.Backdrop = route
				x.details.background = serve
			}
		}
	}
}
