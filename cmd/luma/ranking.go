package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"sort"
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

// Build normalized binary TF-IDF vectors once, lazily on the first explicit
// story vote. Each refresh sums voted vectors instead of comparing all pairs.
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
	vectors := sync.OnceValue(func() [][]storyTerm { return storyVectors(items) })
	features := make([][]rankFeature, len(items))
	freq := map[rankFeature]int{}
	for i, x := range items {
		seen := map[rankFeature]bool{}
		add := func(kind string, names []string) {
			for _, s := range names {
				k := rankFeature{kind, strings.TrimSpace(s)}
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
				if p.Favorite {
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
		for i, x := range items {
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
				}
			}
			if len(profile) > 0 {
				score, best, keyword := 0.0, 0.0, ""
				for _, term := range vectors()[i] {
					value := profile[term.word] * term.weight
					score += value
					if value > best {
						best, keyword = value, term.word
					}
				}
				row.Score += score
				if score > 0 {
					row.Why = append(row.Why, "剧情相似 · "+keyword)
				}
			}
			if row.Score > 0 {
				choices = append(choices, candidate{row, strings.ToLower(strings.TrimSpace(x.details.Series)), x.details.Season, x.details.Episode})
			}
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
