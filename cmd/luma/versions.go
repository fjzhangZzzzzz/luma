package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var releaseYear = regexp.MustCompile("^[1-9][0-9]{3}$")

var imdbMovie = regexp.MustCompile(`^tt[0-9]{7,12}$`)
var tmdbMovie = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)

// Prefer a movie's explicit IMDb identity, then TMDB. Conflicting or malformed
// recognized IDs require correction in the sidecar before sharing favorites.
func movieIdentity(m metadata) (string, bool) {
	if m.XMLName.Local != "movie" && len(m.movieKeys) == 0 {
		return "", false
	}
	ids := map[string]string{}
	for provider, key := range m.movieKeys {
		ids[provider] = key
	}
	for _, v := range m.Identifiers {
		provider := strings.ToLower(strings.TrimSpace(v.Provider))
		value := strings.TrimSpace(v.Value)
		if provider != "imdb" && provider != "tmdb" {
			continue
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte("movie:"+provider+":"+value)))
		if provider == "imdb" && !imdbMovie.MatchString(value) || provider == "tmdb" && !tmdbMovie.MatchString(value) || ids[provider] != "" && ids[provider] != key {
			return "", true
		}
		ids[provider] = key
	}
	for _, provider := range []string{"imdb", "tmdb"} {
		if id := ids[provider]; id != "" {
			return id, true
		}
	}
	return "", false
}

// A translated synopsis must not change
// the grouping. File IDs remain the sole keys for streams and progress.
func workID(m metadata) string {
	if m.XMLName.Local != "" && m.XMLName.Local != "movie" || m.Series != "" || m.Season != 0 || m.Episode != 0 {
		return ""
	}
	if id, explicit := movieIdentity(m); explicit {
		return id
	}
	return synopsisID(m)
}

func synopsisID(m metadata) string {
	title, year, plot := strings.TrimSpace(m.Title), strings.TrimSpace(m.Year), strings.TrimSpace(m.Plot)
	if m.OriginalPlot != "" {
		plot = strings.TrimSpace(m.OriginalPlot)
	}
	if title == "" || !releaseYear.MatchString(year) || len([]rune(plot)) < 20 {
		return ""
	}
	data, _ := json.Marshal([]string{title, year, plot})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Count each work once in both the feature frequencies and the feedback.
// Conflicting editorial votes cancel. Technical complaints stay file-local.
func groupRanking(items []item) func(map[string]state) []recommendation {
	return scoreWorks(items, nil)
}

func scoreWorks(items []item, review map[string]int64) func(map[string]state) []recommendation {
	var groups [][]string
	var unique []item
	seen := map[string]int{}
	for _, x := range items {
		key := workID(x.details)
		if j, ok := seen[key]; key != "" && ok {
			groups[j] = append(groups[j], x.ID)
			continue
		}
		seen[key] = len(groups)
		groups = append(groups, []string{x.ID})
		unique = append(unique, x)
	}
	rank := scoreLibrary(unique, review)
	return func(states map[string]state) []recommendation {
		merged := map[string]state{}
		for _, ids := range groups {
			var result state
			present, conflict := false, false
			for _, id := range ids {
				s, ok := states[id]
				if !ok {
					continue
				}
				present = true
				result.Favorite = result.Favorite || s.Favorite
				if s.Rating == "" {
					continue
				}
				technical := s.Reason == "quality" || s.Reason == "subtitles" || s.Reason == "duplicate"
				if result.Rating == "" || result.Reason == "quality" || result.Reason == "subtitles" || result.Reason == "duplicate" {
					result.Rating, result.Reason = s.Rating, s.Reason
				} else if !technical && (result.Rating != s.Rating || result.Reason != s.Reason) {
					conflict = true
				}
			}
			if conflict {
				result.Reason = "duplicate"
			}
			if present {
				merged[ids[0]] = result
			}
		}
		return rank(merged)
	}
}
