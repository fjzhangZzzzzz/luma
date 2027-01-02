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
	return discoverListingDetails(ctx, db, endpoint, 0, nil, nil)
}

func discoverListingDetails(ctx context.Context, db *sql.DB, endpoint string, limit int, collect func([]feedCandidate), art map[string]string) error {
	if endpoint == "" {
		return nil
	}
	var feed []byte
	err := fetchDocument(ctx, endpoint, []string{"text/html"}, func(data []byte) error {
		var err error
		feed, err = parseListingArt(data, endpoint, art)
		if err != nil {
			return err
		}
		if err = initQueue(db); err != nil {
			return err
		}
		// 列表中的评分缺少已核实的投票数，此处不得据此判定来源合格。
		return importFeed(db, feed)
	})
	if err == nil && collect != nil && isPublisher(endpoint) {
		var cards []feedCandidate
		if json.Unmarshal(feed, &cards) == nil && len(cards) > 0 {
			collect(cards)
		}
	}
	if err == nil && limit > 0 && isPublisher(endpoint) {
		if e := enrichPublisher(ctx, db, feed, limit, endpoint); e != nil {
			if e == discoveryIssue("unavailable") {
				return discoveryIssue("details")
			}
			return e
		}
	}
	return err
}

var listingScore = regexp.MustCompile(`^\(?([0-9](?:\.[0-9]{1,2})?|10(?:\.0{1,2})?)\)?$`)

type listingCard struct {
	cover   string
	linked  bool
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
	// 列表无法反映完整的版本清单，不得从宣传文案推断质量。
	v.Height = 0
	score := c.value("score")
	if m := listingScore.FindStringSubmatch(score); m != nil && strings.HasPrefix(score, "(") == strings.HasSuffix(score, ")") {
		n, _ := strconv.ParseFloat(m[1], 64)
		v.Ratings = candidateRatings{{Source: "Listing", Score: n}}
	}
	return v, true
}

// 只对页面做词法分析，不执行页面内容。仅读取卡片明确提供的字段，
// 忽略含链接、图片 URL、事件处理器或嵌入文档数据的属性。
const publisherReleases = "https://attackers.net/works/list/release"

var publisherNames = map[string]string{publisherReleases: "Attackers", "https://s1s1s1.com/works/list/release": "S1", "https://moodyz.com/works/list/release": "MOODYZ"}

func isPublisher(endpoint string) bool { return publisherNames[endpoint] != "" }
func publisherOrigin(endpoint string) string {
	return strings.TrimSuffix(endpoint, "/works/list/release")
}
func publisherQuota(listing []string, endpoint string, total int) int {
	if !isPublisher(endpoint) {
		return 0
	}
	n, index := 0, 0
	for _, address := range listing {
		if isPublisher(address) {
			if address == endpoint {
				index = n
			}
			n++
		}
	}
	if n == 0 {
		return 0
	}
	if index < total%n {
		return total/n + 1
	}
	return total / n
}

var publisherDetail = regexp.MustCompile(`^/works/detail/([a-zA-Z]{2,12})([0-9]{3,5})$`)

func listingJSON(data []byte) ([]byte, error) {
	return parseListing(data, "")
}

func parseListing(data []byte, endpoint string) ([]byte, error) {
	return parseListingArt(data, endpoint, nil)
}
func parseListingArt(data []byte, endpoint string, art map[string]string) ([]byte, error) {
	publisher := isPublisher(endpoint)
	origin := publisherOrigin(endpoint)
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
		if kind != html.StartTagToken && kind != html.EndTagToken && !(art != nil && publisher && kind == html.SelfClosingTagToken) {
			continue
		}
		name, attrs := z.TagName()
		tag := string(name)
		if kind == html.SelfClosingTagToken && tag != "img" {
			continue
		}
		if tag == "script" || tag == "style" || tag == "template" || tag == "noscript" {
			if kind == html.StartTagToken {
				ignored++
			} else if ignored > 0 {
				ignored--
			}
			continue
		}
		// 仅在明确配置的发行页解析卡片内的同站详情标识，禁止跟随链接。
		if publisher && ignored == 0 && card != nil && tag == "a" && kind == html.StartTagToken {
			for attrs {
				k, v, more := z.TagAttr()
				attrs = more
				if string(k) != "href" {
					continue
				}
				path, ok := strings.CutPrefix(string(v), origin)
				if !ok {
					continue
				}
				m := publisherDetail.FindStringSubmatch(path)
				if m == nil {
					continue
				}
				id := strings.ToUpper(m[1]) + "-" + m[2]
				if old := card.value("id"); old != "" && old != id {
					card.invalid = true
				}
				b := new(strings.Builder)
				b.WriteString(id)
				card.fields["id"] = b
				card.linked = true
			}
		}
		if art != nil && publisher && card != nil && ignored == 0 {
			if tag == "a" && kind == html.EndTagToken {
				card.linked = false
			}
			if tag == "img" && card.linked {
				for attrs {
					k, v, more := z.TagAttr()
					attrs = more
					if string(k) == "data-src" && publisherJPEG.Match(v) {
						if card.cover != "" && card.cover != string(v) {
							card.cover = "-"
						} else {
							card.cover = string(v)
						}
					}
				}
			}
		}
		if publisher && ignored == 0 && card != nil && tag == "p" {
			if kind == html.EndTagToken {
				field = ""
				continue
			}
			for attrs {
				k, v, more := z.TagAttr()
				attrs = more
				if string(k) == "class" && slices.Contains(strings.Fields(string(v)), "text") {
					if card.fields["title"] != nil {
						// 同一卡片出现多个标题时，只使用编号。
						card.fields["title"].Reset()
						field = ""
						break
					}
					field = "title"
					card.fields[field] = new(strings.Builder)
				}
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
				v, ok := card.candidate()
				if publisher && !ok && !card.invalid {
					delete(card.fields, "title")
					v, ok = card.candidate()
				}
				if ok && art != nil && card.cover != "" && publicCode.MatchString(v.Code) {
					if old := art[v.Code]; old != "" && old != card.cover {
						art[v.Code] = "-"
					} else {
						art[v.Code] = card.cover
					}
				}
				if ok && !seen[v.Code] {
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
		if (publisher && slices.Contains(classes, "c-card")) || (!publisher && slices.Contains(classes, "video")) {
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
		if publisher {
			continue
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
