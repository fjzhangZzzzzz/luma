package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

func discoverListing(ctx context.Context, db *sql.DB, endpoint string) error {
	if endpoint == "" {
		return nil
	}
	return fetchDocument(ctx, endpoint, []string{"text/html"}, func(data []byte) error {
		feed, err := listingJSON(data)
		if err != nil {
			return err
		}
		if err = initQueue(db); err != nil {
			return err
		}
		// Listing scores lack verified vote counts. Never qualify a source here.
		return importFeed(db, feed)
	})
}

var listingScore = regexp.MustCompile(`^\(?([0-9](?:\.[0-9]{1,2})?|10(?:\.0{1,2})?)\)?$`)

type listingCard struct {
	fields  map[string]*strings.Builder
	invalid bool
}

func (c listingCard) value(key string) string {
	if b := c.fields[key]; b != nil {
		return strings.Join(strings.Fields(b.String()), " ")
	}
	return ""
}

func (c listingCard) candidate() (feedCandidate, bool) {
	var empty feedCandidate
	code := strings.ToUpper(c.value("id"))
	title := c.value("title")
	if c.invalid || code == "" || feedCode.FindString(code) != code || !feedPlain(title) || strings.ContainsAny(title, `/\`) {
		return empty, false
	}
	if title == "" {
		title = code
	}
	if !feedCode.MatchString(title) {
		title = code + " " + title
	}
	v, ok := syndicationCandidate(title, candidateFeatures{})
	if !ok || v.Code != code {
		return empty, false
	}
	// A listing is not a version inventory. Never infer quality from promotional text.
	v.Height = 0
	score := c.value("score")
	if m := listingScore.FindStringSubmatch(score); m != nil && strings.HasPrefix(score, "(") == strings.HasSuffix(score, ")") {
		n, _ := strconv.ParseFloat(m[1], 64)
		v.Ratings = candidateRatings{{Source: "Listing", Score: n}}
	}
	return v, true
}

// Tokenize an inert page. Read only explicit card fields, never attributes
// containing links, image URLs, event handlers or embedded document data.
func listingJSON(data []byte) ([]byte, error) {
	if len(data) > maxDiscoveryBytes || !utf8.Valid(data) {
		return nil, errDiscovery
	}
	z := html.NewTokenizer(bytes.NewReader(data))
	z.SetMaxBuf(128 << 10)
	var out []feedCandidate
	seen := map[string]bool{}
	var card *listingCard
	var depth, fieldDepth, ignored, cards int
	var field string
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if z.Err() != io.EOF || card != nil || len(out) == 0 {
				return nil, errDiscovery
			}
			return json.Marshal(out)
		}
		if kind == html.TextToken {
			if ignored == 0 && card != nil && field != "" {
				b := card.fields[field]
				if b.Len() > 4096 {
					card.invalid = true
					continue
				}
				b.Write(z.Text())
			}
			continue
		}
		if kind != html.StartTagToken && kind != html.EndTagToken {
			continue
		}
		name, attrs := z.TagName()
		tag := string(name)
		if tag == "script" || tag == "style" || tag == "template" || tag == "noscript" {
			if kind == html.StartTagToken {
				ignored++
			} else if ignored > 0 {
				ignored--
			}
			continue
		}
		if ignored != 0 || tag != "div" {
			continue
		}
		if kind == html.EndTagToken {
			if card == nil {
				continue
			}
			if depth == fieldDepth {
				field = ""
				fieldDepth = 0
			}
			depth--
			if depth == 0 {
				if v, ok := card.candidate(); ok && !seen[v.Code] {
					seen[v.Code] = true
					out = append(out, v)
				}
				card = nil
			}
			continue
		}
		var classes []string
		for attrs {
			k, v, more := z.TagAttr()
			attrs = more
			if string(k) == "class" {
				classes = strings.Fields(string(v))
			}
		}
		if slices.Contains(classes, "video") {
			if card != nil {
				return nil, errDiscovery
			}
			cards++
			if cards > 500 {
				return nil, errDiscovery
			}
			card = &listingCard{fields: map[string]*strings.Builder{}}
		}
		if card == nil {
			continue
		}
		depth++
		if depth > 48 {
			return nil, errDiscovery
		}
		for _, key := range []string{"id", "title", "score"} {
			if !slices.Contains(classes, key) {
				continue
			}
			if field != "" || card.fields[key] != nil {
				card.invalid = true
				continue
			}
			field = key
			fieldDepth = depth
			card.fields[key] = new(strings.Builder)
		}
	}
}
