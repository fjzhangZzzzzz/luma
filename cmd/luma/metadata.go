package main

import (
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
)

type metadata struct {
	Title  string   `xml:"title" json:"title,omitempty"`
	Plot   string   `xml:"plot" json:"plot,omitempty"`
	Year   string   `xml:"year" json:"year,omitempty"`
	Actors []string `xml:"actor>name" json:"actors,omitempty"`
	Genres []string `xml:"genre" json:"genres,omitempty"`
	Poster string   `xml:"-" json:"poster,omitempty"`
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

func describe(root *os.Root, x *item) {
	stem := strings.TrimSuffix(x.Name, path.Ext(x.Name))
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
