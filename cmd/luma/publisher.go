package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var publisherDVD = regexp.MustCompile(`(?:^|\s)品番\s+(?:DVD|Blu-ray)\s+([A-Za-z]{2,12})([0-9]{3,5})(?:\s|$)`)

func publisherAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
func publisherClass(n *html.Node, key string) bool {
	return slices.Contains(strings.Fields(publisherAttr(n, "class")), key)
}
func publisherText(n *html.Node) string {
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type == html.ElementNode {
			switch node.Data {
			case "script", "style", "noscript", "template":
				return
			case "br", "div", "span", "p":
				b.WriteByte(' ')
			}
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
		if node.Type == html.ElementNode {
			b.WriteByte(' ')
		}
	}
	visit(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// 仅解析当前作品资料表。页脚和相关推荐中的演员不得混入。
type titleMismatch struct{ title, source string }

func (titleMismatch) Error() string { return "发行方标题不一致" }

func recordTitleMismatch(db *sql.DB, item feedCandidate, conflict titleMismatch) error {
	_, err := db.Exec(`INSERT INTO candidate_features(candidate,features)
 SELECT id,json_object('publisherTitle',?,'publisherSource',?) FROM candidates WHERE code=? AND title=? AND status='pending'
 ON CONFLICT(candidate) DO UPDATE SET features=json_set(features,'$.publisherTitle',?,'$.publisherSource',?) WHERE coalesce(json_extract(features,'$.publisherSource'),'Attackers')=? OR json_extract(features,'$.publisherTitle') IS NULL`, conflict.title, conflict.source, item.Code, item.Title, conflict.title, conflict.source, conflict.source)
	return err
}

func publisherFeatures(data []byte, item feedCandidate, release string) (candidateFeatures, error) {
	var v candidateFeatures
	if len(data) > maxDiscoveryBytes || !utf8.Valid(data) {
		return v, errDiscovery
	}
	root, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return v, errDiscovery
	}
	var table, title, plot *html.Node
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		var target **html.Node
		switch {
		case n.Data == "h2" && publisherClass(n, "p-workPage__title"):
			target = &title
		case n.Data == "p" && publisherClass(n, "p-workPage__text"):
			target = &plot
		case n.Data == "div" && publisherClass(n, "p-workPage__table"):
			target = &table
		default:
			continue
		}
		if *target != nil {
			return v, errDiscovery
		}
		*target = n
	}
	if table == nil || title == nil || plot == nil {
		return v, errDiscovery
	}
	matches := publisherDVD.FindAllStringSubmatch(publisherText(table), 2)
	if len(matches) != 1 || strings.ToUpper(matches[0][1])+"-"+matches[0][2] != item.Code {
		return v, errDiscovery
	}
	name := publisherText(title)
	if name == "" || len(name) > 2048 || !feedPlain(name) {
		return v, errDiscovery
	}
	if item.Code+" "+name != item.Title {
		return v, titleMismatch{item.Code + " " + name, publisherNames[release]}
	}
	v.Plot = publisherText(plot)
	field := ""
	for n := range table.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		if publisherClass(n, "th") {
			field = publisherText(n)
		}
		if n.Data != "a" {
			continue
		}
		href := publisherAttr(n, "href")
		var names *[]string
		switch {
		case field == "女優" && strings.HasPrefix(href, publisherOrigin(release)+"/actress/detail/"):
			names = &v.Actors
		case field == "ジャンル" && strings.HasPrefix(href, publisherOrigin(release)+"/works/list/genre/"):
			names = &v.Genres
		default:
			continue
		}
		if name := publisherText(n); name != "" && !slices.Contains(*names, name) {
			*names = append(*names, name)
		}
	}
	if !v.valid() || v.Plot == "" || !feedPlain(v.Plot) {
		return candidateFeatures{}, errDiscovery
	}
	return v, nil
}

// 只用刚取得的公开卡片编号构造固定同站地址，绝不枚举本地库发起外查。
func enrichPublisher(ctx context.Context, db *sql.DB, feed []byte, limit int, release string) error {
	var cards []feedCandidate
	if json.Unmarshal(feed, &cards) != nil {
		return errDiscovery
	}
	var last error
	calls := 0
	// 同一来源已经发现的标题冲突放到末尾复查，避免占满后续新作的请求额度。
	firstPass := len(cards)
	for i := 0; i < len(cards); i++ {
		item := cards[i]
		if calls >= limit {
			break
		}
		if item.Title == item.Code {
			continue
		}
		var raw string
		err := db.QueryRowContext(ctx, `SELECT coalesce(f.features,'{}') FROM candidates c LEFT JOIN candidate_features f ON c.id=f.candidate WHERE c.code=? AND c.title=? AND c.status='pending'`, item.Code, item.Title).Scan(&raw)
		if err == sql.ErrNoRows {
			continue
		}
		var current storedFeatures
		if err != nil || json.Unmarshal([]byte(raw), &current) != nil {
			return errDiscovery
		}
		source := current.PublisherSource
		if source == "" {
			source = "Attackers"
		}
		recheck := current.PublisherTitle != "" && source == publisherNames[release]
		if recheck && i < firstPass {
			cards = append(cards, item)
			continue
		}
		if !recheck && current.Plot != "" && len(current.Actors) > 0 && len(current.Genres) > 0 {
			continue
		}
		if !recheck && slices.ContainsFunc(current.Evidence, func(e featureEvidence) bool { return e.Source == publisherNames[release] }) {
			continue
		}
		endpoint := publisherOrigin(release) + "/works/detail/" + strings.ReplaceAll(item.Code, "-", "")
		if !publisherDetail.MatchString(strings.TrimPrefix(endpoint, publisherOrigin(release))) {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		calls++
		err = fetchDocument(ctx, endpoint, []string{"text/html"}, func(data []byte) error {
			v, e := publisherFeatures(data, item, release)
			if mismatch, ok := e.(titleMismatch); ok {
				return recordTitleMismatch(db, item, mismatch)
			}
			if e != nil {
				return e
			}
			tx, e := db.BeginTx(ctx, nil)
			if e != nil {
				return e
			}
			defer tx.Rollback()
			if e = saveSourcedFeatures(tx, item.Code, v, publisherNames[release]); e != nil {
				return e
			}
			if _, e = tx.Exec(`UPDATE candidate_features SET features=json_remove(features,'$.publisherTitle','$.publisherSource') WHERE candidate IN (SELECT id FROM candidates WHERE code=? AND title=? AND status='pending') AND json_extract(features,'$.publisherTitle') IS NOT NULL AND coalesce(json_extract(features,'$.publisherSource'),'Attackers')=?`, item.Code, item.Title, publisherNames[release]); e != nil {
				return e
			}
			return tx.Commit()
		})
		if err != nil {
			if err != discoveryIssue("rejected") {
				return err
			}
			last = discoveryIssue("mismatch")
		}
	}
	return last
}
