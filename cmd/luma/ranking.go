package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type recommendation struct {
	ID    string   `json:"id"`
	Score float64  `json:"score"`
	Why   []string `json:"why"`
}

type rankFeature struct{ kind, name string }
type storyTerm struct {
	word   string
	weight float64
}

var storyWords = regexp.MustCompile(`\p{Han}+|[a-z]{3,}`)
var storyStop = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields("the and for from that this with into are was were has her his their they who when after while about through but one two she him its 的是 一个 一名 他的 她的 他们 自己 发现 为了 故事") {
		m[s] = true
	}
	return m
}()

func storyTokens(plot string) []string {
	plot = strings.Map(func(r rune) rune {
		if r >= 'Ａ' && r <= 'Ｚ' || r >= 'ａ' && r <= 'ｚ' {
			r -= 0xfee0
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, plot)
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if !seen[t] && !storyStop[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, s := range storyWords.FindAllString(plot, -1) {
		if s[0] < 128 {
			add(s)
			continue
		}
		var prev rune
		for _, r := range s {
			if prev != 0 {
				add(string([]rune{prev, r}))
			}
			prev = r
		}
	}
	return out
}

// 首次收到明确的剧情评价时，才一次性构建归一化的二值 TF-IDF 向量。
// 每次刷新只对已评价的向量求和，无需逐对比较。
func storyVectors(items []item) [][]storyTerm {
	docs := make([][]storyTerm, len(items))
	freq := map[string]int{}
	total := 0
	for i, x := range items {
		for _, word := range storyTokens(x.details.Plot) {
			docs[i] = append(docs[i], storyTerm{word: word})
			freq[word]++
		}
		if len(docs[i]) > 0 {
			total++
		}
	}
	for _, doc := range docs {
		sum := 0.0
		for i, t := range doc {
			w := 1 + math.Log(float64(total+1)/float64(freq[t.word]+1))
			doc[i].weight = w
			sum += w * w
		}
		norm := math.Sqrt(sum)
		for i := range doc {
			doc[i].weight /= norm
		}
	}
	return docs
}

func rankLibrary(items []item) func(map[string]state) []recommendation {
	return scoreLibrary(items, nil)
}

// 格式和发行标签保留在原资料中，不作为题材偏好。
func contentGenre(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "hd", "full hd", "4k", "8k", "720p", "1080p", "2160p", "高清", "ハイビジョン", "dvd", "blu-ray", "中文字幕", "独占配信", "配信専用", "先行配信", "独家发行", "独家配信", "単体作品", "单体作品", "單體作品":
		return false
	}
	return true
}

// 审核评分考虑中性和负面反馈，播放客户端只展示正面推荐。
func scoreLibrary(items []item, review map[string]int64) func(map[string]state) []recommendation {
	vectors := sync.OnceValue(func() [][]storyTerm { return storyVectors(items) })
	features := make([][]rankFeature, len(items))
	freq := map[rankFeature]int{}
	for i, x := range items {
		seen := map[rankFeature]bool{}
		add := func(kind string, names []string) {
			for _, s := range names {
				k := rankFeature{kind, strings.TrimSpace(s)}
				if kind == "theme" && !contentGenre(k.name) {
					continue
				}
				if k.name != "" && !seen[k] {
					features[i] = append(features[i], k)
					seen[k] = true
					freq[k]++
				}
			}
		}
		add("cast", x.details.Actors)
		add("theme", x.details.Genres)
	}
	return func(states map[string]state) []recommendation {
		weights := map[rankFeature]float64{}
		profile := map[string]float64{}
		for i, x := range items {
			p := states[x.ID]
			var vote float64
			switch p.Rating {
			case "like":
				vote = 1
			case "dislike":
				vote = -1
			}
			for _, k := range features[i] {
				// 私有作品未指定题材原因时，沿用想看清单的常见标签阈值。
				common := x.details.PrivateCode != "" && k.kind == "theme" && len(items) >= 20 && freq[k]*10 > len(items)
				if common && p.Reason != "theme" {
					continue
				}
				if p.Favorite && !common {
					weights[k] += 2
				}
				if p.Reason == "" || p.Reason == k.kind {
					weights[k] += vote
				}
			}
			if p.Reason == "story" && vote != 0 {
				for _, term := range vectors()[i] {
					profile[term.word] += vote * term.weight
				}
			}
		}
		type candidate struct {
			recommendation
			series          string
			season, episode int
		}
		choices := make([]candidate, 0)
		var scored []recommendation
		for i, x := range items {
			if review != nil && review[x.ID] == 0 {
				continue
			}
			if p, ok := states[x.ID]; !ok || p.Favorite || p.Rating != "" {
				continue
			}
			row := recommendation{ID: x.ID, Why: []string{}}
			for _, k := range features[i] {
				w := weights[k] / math.Sqrt(float64(max(1, freq[k]-1)))
				label := "题材 · "
				if k.kind == "cast" {
					w *= 2
					label = "演员 · "
				}
				row.Score += w
				if w > 0 {
					row.Why = append(row.Why, label+k.name)
				} else if review != nil && w < 0 {
					row.Why = append(row.Why, "不喜欢的"+label+k.name)
				}
			}
			if len(profile) > 0 {
				score, best, keyword := 0.0, 0.0, ""
				worst, negative := 0.0, ""
				for _, term := range vectors()[i] {
					value := profile[term.word] * term.weight
					score += value
					if review != nil && value < worst {
						worst, negative = value, term.word
					}
					if value > best {
						best, keyword = value, term.word
					}
				}
				row.Score += score
				if score > 0 {
					row.Why = append(row.Why, "剧情相似 · "+keyword)
				} else if review != nil && score < 0 {
					row.Why = append(row.Why, "与不喜欢的剧情相似 · "+negative)
				}
			}
			if review != nil {
				scored = append(scored, row)
				continue
			}
			if row.Score > 0 {
				choices = append(choices, candidate{row, strings.ToLower(strings.TrimSpace(x.details.Series)), x.details.Season, x.details.Episode})
			}
		}
		if review != nil {
			return scored
		}
		sort.Slice(choices, func(i, j int) bool {
			a, b := choices[i], choices[j]
			if a.Score != b.Score {
				return a.Score > b.Score
			}
			if a.series != b.series {
				return a.series < b.series
			}
			if a.season != b.season {
				return a.season < b.season
			}
			if a.episode != b.episode {
				return a.episode < b.episode
			}
			return a.ID < b.ID
		})
		result := make([]recommendation, 0, 12)
		seen := map[string]bool{}
		for _, v := range choices {
			if v.series != "" && seen[v.series] {
				continue
			}
			seen[v.series] = true
			result = append(result, v.recommendation)
			if len(result) == 12 {
				break
			}
		}
		return result
	}
}

func registerRanking(mux *http.ServeMux, items []item, db *sql.DB) {
	registerFeedbackImpact(mux, items, db)
	registerPaste(mux, db)
	registerPreviewTaste(mux, db)
	registerReviewActors(mux, db)
	registerInterest(mux, db)
	registerRatingRecheck(mux, db)
	mux.HandleFunc("GET /api/v1/shortlist", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if _, guest := guestFrom(r); guest {
			w.WriteHeader(403)
			return
		}
		var favorites []string
		if privateReview(r) {
			prefs, err := readReviewActors(db)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			favorites = prefs.Actors
		}
		rows, e := rankedShortlist(db, items, favorites, privateReview(r))
		if e != nil {
			w.WriteHeader(500)
			return
		}
		if privateReview(r) && r.URL.Query().Get("view") == "home" {
			orderDiscoveryHome(rows)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rows)
	})
	rank := groupRanking(items)
	mux.HandleFunc("GET /api/v1/recommendations", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		states, e := requestStates(db, r)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if g, ok := guestFrom(r); ok {
			selected := make([]item, 0, len(g.IDs))
			for _, v := range items {
				if g.IDs[v.ID] {
					selected = append(selected, v)
				}
			}
			json.NewEncoder(w).Encode(groupRanking(selected)(states))
			return
		}
		hidden, e := recommendationExclusions(db, items)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		for id := range hidden {
			delete(states, id)
		}
		json.NewEncoder(w).Encode(rank(states))
	})
}

type shortlistVersion struct {
	EstimatedBytes int64  `json:"estimatedBytes,omitempty"`
	Height         int    `json:"height"`
	Subtitles      bool   `json:"subtitles"`
	Blocked        bool   `json:"blocked"`
	Reason         string `json:"reason"`
}

type reviewSummary struct {
	IndexEmptyAt    int64            `json:"indexEmptyAt,omitempty"`
	Weekly          *weeklyScore     `json:"weekly,omitempty"`
	IndexHints      []indexHint      `json:"indexHints,omitempty"`
	HasPlot         bool             `json:"hasPlot,omitempty"`
	FirstImportedAt int64            `json:"firstImportedAt,omitempty"`
	Code            string           `json:"code,omitempty"`
	Title           string           `json:"title,omitempty"`
	Height          int              `json:"height,omitempty"`
	Actors          []string         `json:"actors,omitempty"`
	Genres          []string         `json:"genres,omitempty"`
	Ratings         candidateRatings `json:"ratings,omitempty"`
}

// 审核分栏仅用于展示，此处不得改变资格或派发状态。
func reviewLane(q queueItem, version *shortlistVersion, f candidateFeatures, favorite bool) string {
	if version != nil && version.Blocked {
		switch version.Reason {
		case belowQualityFloor:
			return "replace"
		case missingReference:
			return "source"
		default:
			return "check"
		}
	}
	if q.Height == 0 {
		return "metadata"
	}
	if q.Suggestion == "archive" {
		if favorite || q.Classic || q.Qualified {
			return "replace"
		}
		if q.Height >= 720 && len(f.Ratings) == 0 {
			return "metadata"
		}
		return "below"
	}
	if favorite || q.Classic || q.Qualified {
		return "priority"
	}
	if len(f.Actors) == 0 && len(f.Genres) == 0 && len(f.Ratings) == 0 && strings.TrimSpace(f.Plot) == "" {
		return "metadata"
	}
	return "normal"
}

type shortlistEntry struct {
	Interest   *candidateInterest `json:"interest,omitempty"`
	Lane       string             `json:"lane,omitempty"`
	Summary    *reviewSummary     `json:"summary,omitempty"`
	Version    *shortlistVersion  `json:"version,omitempty"`
	ID         int64              `json:"id"`
	Score      float64            `json:"score"`
	Why        []string           `json:"why"`
	Suggestion string             `json:"suggestion"`
}

// 首页保留跳过项供撤销和统计，展示时再过滤。审核分组不参与比较。
func orderDiscoveryHome(rows []shortlistEntry) {
	want := func(x shortlistEntry) bool { return x.Interest != nil && x.Interest.Choice == "want" }
	tie := func(x shortlistEntry) float64 {
		if x.Summary == nil {
			return 0
		}
		return ratingTieBreak(x.Summary.Ratings)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if want(a) != want(b) {
			return want(a)
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if ar, br := tie(a), tie(b); ar != br {
			return ar > br
		}
		return a.ID > b.ID
	})
}

func candidateShortlist(db *sql.DB, items []item) ([]shortlistEntry, error) {
	return rankedShortlist(db, items, nil, false)
}

func rankedShortlist(db *sql.DB, items []item, favorites []string, private bool) ([]shortlistEntry, error) {
	return rankShortlist(db, items, favorites, private, nil)
}

func rankShortlist(db *sql.DB, items []item, favorites []string, private bool, comparison *feedbackComparison) ([]shortlistEntry, error) {
	preferred := map[string]bool{}
	for _, name := range favorites {
		preferred[strings.ToLower(name)] = true
	}
	cast := map[int64]string{}
	ratings := map[int64]float64{}
	summaries := map[int64]*reviewSummary{}
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	plans, e := plansForStatus(tx, "pending")
	if e != nil {
		return nil, e
	}
	matches := make(map[int64]*shortlistVersion, len(plans))
	for _, p := range plans {
		v := &shortlistVersion{Height: p.Height, Subtitles: p.Subtitles, Blocked: p.Blocked, Reason: p.Reason}
		if private && p.SourceID != "" {
			if e = tx.QueryRow("SELECT COALESCE((SELECT bytes FROM temp.plan_sizes WHERE source_id=?),0)", p.SourceID).Scan(&v.EstimatedBytes); e != nil {
				return nil, e
			}
		}
		matches[p.ID] = v
	}
	all := append([]item(nil), items...)
	var weekly map[string]*weeklyScore
	var hints map[string][]indexHint
	var emptyChecks map[string]int64
	if private {
		emptyChecks, e = emptySampleTimes(tx)
		if e != nil {
			return nil, e
		}
		weekly, e = weeklySnapshot(tx)
		if e != nil {
			return nil, e
		}
		hints, e = readHints(tx)
		if e != nil {
			return nil, e
		}
		if err := fillImportEvidence(tx, all, nil); err != nil {
			return nil, err
		}
	}
	rows, e := tx.Query(`SELECT c.id,c.code,c.title,c.height,c.classic,c.qualified,coalesce(f.features,'{}'),coalesce(i.first_at,0)
 FROM candidates c LEFT JOIN candidate_features f ON f.candidate=c.id
 LEFT JOIN (SELECT candidate,min(at) first_at FROM candidate_events WHERE action='import' AND ? GROUP BY candidate) i ON i.candidate=c.id WHERE c.status='pending' ORDER BY c.id`, private)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	review := map[string]int64{}
	tiers := map[int64]string{}
	lanes := map[int64]string{}

	for rows.Next() {
		var q queueItem
		var encoded string
		var firstImportedAt int64
		var features candidateFeatures
		if e = rows.Scan(&q.ID, &q.Code, &q.Title, &q.Height, &q.Classic, &q.Qualified, &encoded, &firstImportedAt); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(encoded), &features); e != nil {
			return nil, e
		}
		id := "pending:" + strconv.FormatInt(q.ID, 10)
		if choice := matches[q.ID]; choice != nil {
			if choice.Blocked {
				q.Suggestion = "review"
			} else {
				q.Height = choice.Height
				q.assess()
			}
		} else {
			q.assess()
		}
		for _, name := range features.Actors {
			if preferred[strings.ToLower(strings.TrimSpace(name))] {
				cast[q.ID] = strings.TrimSpace(name)
				break
			}
		}
		if private {
			lanes[q.ID] = reviewLane(q, matches[q.ID], features, cast[q.ID] != "")
			summaries[q.ID] = &reviewSummary{Weekly: weekly[q.Code], IndexEmptyAt: emptyChecks[q.Code], IndexHints: hints[q.Code], HasPlot: features.Plot != "", FirstImportedAt: firstImportedAt, Code: q.Code, Title: q.Title, Height: q.Height, Actors: features.Actors, Genres: features.Genres, Ratings: features.Ratings}
		}
		ratings[q.ID] = ratingTieBreak(features.Ratings)
		review[id] = q.ID
		tiers[q.ID] = q.Suggestion
		all = append(all, item{ID: id, details: metadata{Actors: features.Actors, Genres: features.Genres, Plot: features.Plot}})
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	result := make([]shortlistEntry, 0, len(review))
	if len(review) == 0 {
		return result, nil
	}
	states, e := readStates(db)
	if e != nil {
		return nil, e
	}
	hidden, e := recommendationExclusions(db, items)
	if e != nil {
		return nil, e
	}
	if comparison != nil {
		for _, x := range items {
			if x.ID == comparison.id || states[x.ID].Rating != "" {
				if code := x.details.PrivateCode; code != "" {
					comparison.omit[code] = true
				}
			}
		}
	}
	for id := range hidden {
		delete(states, id)
	}
	if private {
		if e = applyPreviewTaste(db, &all, states); e != nil {
			return nil, e
		}
	}
	for id := range review {
		states[id] = state{}
	}
	score := scoreWorks(all, review)
	current := score(states)
	if comparison != nil {
		comparison.compare(states, score, current, review)
	}
	for _, row := range current {
		id := review[row.ID]
		if name := cast[id]; name != "" {
			row.Score += 2
			row.Why = append([]string{"特别喜欢的演员 · " + name}, row.Why...)
		}
		if ratings[id] != 0 {
			row.Why = append(row.Why, "同分参考评分及评价人数")
		}
		result = append(result, shortlistEntry{Lane: lanes[id], Summary: summaries[id], ID: id, Score: row.Score, Why: row.Why, Suggestion: tiers[id], Version: matches[id]})
	}
	if private {
		interests, err := readInterests(db)
		if err != nil {
			return nil, err
		}
		applyCandidateInterests(result, interests)
	}
	priority := map[string]int{"approve": 2, "review": 1, "archive": 0}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Interest != nil && b.Interest != nil {
			if (a.Interest.Choice == "skip") != (b.Interest.Choice == "skip") {
				return b.Interest.Choice == "skip"
			}
			if a.Suggestion == b.Suggestion && (a.Interest.Choice == "want") != (b.Interest.Choice == "want") {
				return a.Interest.Choice == "want"
			}
		}
		if a.Suggestion != b.Suggestion {
			return priority[a.Suggestion] > priority[b.Suggestion]
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if ratings[a.ID] != ratings[b.ID] {
			return ratings[a.ID] > ratings[b.ID]
		}
		return a.ID > b.ID
	})
	return result, nil
}

// 只修改私有排名副本，不得将审核元数据发布到媒体库。
func fillImportEvidence(tx *sql.Tx, items []item, poster func(*item, string, int64, int64)) error {
	rows, err := tx.Query(`SELECT i.media_id,i.bytes,i.modified,c.code,coalesce(f.features,'{}') FROM import_evidence i
 LEFT JOIN candidate_features f ON f.candidate=i.candidate
 JOIN candidates c ON c.id=i.candidate WHERE c.status='approved'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	local := map[string]*item{}
	for i := range items {
		if items[i].details.matchesImport != nil {
			local[items[i].ID] = &items[i]
		}
	}
	for rows.Next() {
		var id, code, raw string
		var size, modified int64
		if err := rows.Scan(&id, &size, &modified, &code, &raw); err != nil {
			return err
		}
		x := local[id]
		if x == nil || !x.details.matchesImport(size, modified) {
			continue
		}
		if poster != nil {
			poster(x, code, size, modified)
		}
		m := &x.details
		var f candidateFeatures
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return err
		}
		if len(m.Actors) == 0 {
			m.Actors = f.Actors
		}
		if len(m.Genres) == 0 {
			m.Genres = f.Genres
		}
		if m.Plot == "" {
			m.Plot = f.Plot
		}
	}
	return rows.Err()
}
