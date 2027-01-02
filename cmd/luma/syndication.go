package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const atomNS = "http://www.w3.org/2005/Atom"

var feedCode = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]{1,15}-[0-9]{2,9}`)
var feedHeight = regexp.MustCompile(`(?i)\b(720|1080|1440|2160|4320)p\b`)

func feedPlain(s string) bool {
	return !strings.ContainsAny(s, "<>") && !strings.Contains(s, "://") && !strings.Contains(strings.ToLower(s), "magnet:")
}
func syndicationCandidate(title string, features candidateFeatures) (feedCandidate, bool) {
	var v feedCandidate
	if !feedPlain(title) || len(title) > 512 {
		return v, false
	}
	locs := feedCode.FindAllStringIndex(title, 2)
	if len(locs) != 1 {
		return v, false
	}
	a, b := locs[0][0], locs[0][1]
	word := func(c byte) bool { return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
	if a > 0 && word(title[a-1]) || b < len(title) && word(title[b]) {
		return v, false
	}
	v.Code = strings.ToUpper(title[a:b])
	v.Title = title
	if sizes := feedHeight.FindAllStringSubmatch(title, 2); len(sizes) == 1 {
		v.Height, _ = strconv.Atoi(sizes[0][1])
	}
	v.candidateFeatures = features
	return v, features.valid()
}

// 只读取 RSS 条目或 Atom 条目下的直接文本子节点。
func syndicationJSON(data []byte) ([]byte, error) {
	return parseSyndication(data, nil)
}

func parseSyndication(data []byte, index func(feedCandidate, int64, string)) ([]byte, error) {
	if len(data) > maxDiscoveryBytes || !utf8.Valid(data) {
		return nil, errDiscovery
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	out := []feedCandidate{}
	var stack []xml.Name
	var root, channel, atom, skip bool
	var count, entry int
	var size int64
	var approx string
	var seenSize bool
	recordSize := func(s string) {
		n, e := strconv.ParseInt(s, 10, 64)
		if e != nil || n <= 0 || n > (1<<53)-1 || seenSize && n != size {
			size = 0
		} else {
			size = n
		}
		seenSize = true
	}
	var field, title string
	var text strings.Builder
	var features candidateFeatures
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errDiscovery
		}
		depth := len(stack)
		switch t := tok.(type) {
		case xml.Directive:
			return nil, errDiscovery
		case xml.StartElement:
			if depth >= 32 {
				return nil, errDiscovery
			}
			n := t.Name
			stack = append(stack, n)
			if depth == 0 {
				if root {
					return nil, errDiscovery
				}
				root = true
				atom = n == (xml.Name{Space: atomNS, Local: "feed"})
				if index != nil && atom {
					return nil, errDiscovery
				}
				if !atom && n != (xml.Name{Local: "rss"}) {
					return nil, errDiscovery
				}
				continue
			}
			if !atom && depth == 1 && n == (xml.Name{Local: "channel"}) {
				if channel {
					return nil, errDiscovery
				}
				channel = true
			}
			if atom && depth == 1 && n == (xml.Name{Space: atomNS, Local: "entry"}) || !atom && depth == 2 && stack[1] == (xml.Name{Local: "channel"}) && n == (xml.Name{Local: "item"}) {
				count++
				if count > 10000 {
					return nil, errDiscovery
				}
				entry = depth + 1
				title = ""
				size, seenSize = 0, false
				approx = ""
				features = candidateFeatures{}
				continue
			}
			if entry == 0 {
				continue
			}
			if depth > entry {
				skip = true
				continue
			}
			if index != nil && n.Local == "attr" && (n.Space == "http://torznab.com/schemas/2015/feed" || n.Space == "http://www.newznab.com/DTD/2010/feeds/attributes/") {
				var key, value string
				for _, a := range t.Attr {
					if a.Name.Space != "" {
						continue
					}
					switch a.Name.Local {
					case "name":
						key = a.Value
					case "value":
						value = a.Value
					}
				}
				if key == "size" {
					recordSize(value)
				}
			}
			if index != nil && n.Space == "https://sukebei.nyaa.si/xmlns/nyaa" && n.Local == "size" {
				field = "approximatePackage"
				skip = false
				text.Reset()
				continue
			}
			if n.Space != stack[0].Space {
				continue
			}
			field = n.Local
			if field == "approximatePackage" {
				field = ""
			}
			skip = false
			text.Reset()
			for _, attr := range t.Attr {
				if attr.Name.Space != "" {
					continue
				}
				if atom && field == "category" && attr.Name.Local == "term" {
					text.WriteString(attr.Value)
				}
				if atom && attr.Name.Local == "type" && attr.Value != "text" && field != "category" {
					skip = true
				}
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return nil, errDiscovery
			}
			if field != "" && !skip && depth == entry+1 {
				if text.Len()+len(t) > 8192 {
					skip = true
				} else {
					text.Write(t)
				}
			}
		case xml.EndElement:
			if entry > 0 && depth == entry+1 && field != "" {
				s := strings.Join(strings.Fields(text.String()), " ")
				if field == "approximatePackage" && !skip && packageLabel.MatchString(s) {
					approx = s
				}
				if index != nil && field == "size" {
					if skip {
						s = ""
					}
					recordSize(s)
				}
				if !skip && feedPlain(s) && s != "" {
					switch field {
					case "title":
						if title != "" {
							return nil, errDiscovery
						}
						title = s
					case "description", "summary":
						if len(s) <= 4096 {
							features.Plot = s
						}
					case "category":
						if len(s) <= 128 && len(features.Genres) < 32 {
							features.Genres = append(features.Genres, s)
						}
					}
				}
				field = ""
			}
			if entry > 0 && depth == entry {
				if v, ok := syndicationCandidate(title, features); ok {
					if index != nil {
						index(v, size, approx)
					} else {
						out = append(out, v)
					}
				}
				entry = 0
			}
			stack = stack[:depth-1]
		}
	}
	if !root || !atom && !channel || len(stack) != 0 || index == nil && count > 0 && len(out) == 0 {
		return nil, errDiscovery
	}
	return json.Marshal(out)
}
