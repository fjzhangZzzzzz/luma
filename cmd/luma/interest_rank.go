package main

import "strings"

// A pre-view choice is weaker than a viewing verdict. Keep it local to
// pending recommendations and never use it to qualify a version.
func applyCandidateInterests(rows []shortlistEntry, interests map[int64]candidateInterest) {
	type evidence struct{ net, count int }
	signals := map[rankFeature]evidence{}
	tags := func(s *reviewSummary) map[rankFeature]bool {
		out := map[rankFeature]bool{}
		if s == nil {
			return out
		}
		for kind, names := range map[string][]string{"cast": s.Actors, "genre": s.Genres} {
			for _, name := range names {
				if key := strings.ToLower(strings.TrimSpace(name)); key != "" {
					out[rankFeature{kind, key}] = true
				}
			}
		}
		return out
	}
	// Common catalog labels say little about an individual's taste.
	frequency := map[rankFeature]int{}
	if len(rows) >= 20 {
		for i := range rows {
			for k := range tags(rows[i].Summary) {
				if k.kind == "genre" {
					frequency[k]++
				}
			}
		}
	}
	for i := range rows {
		vote := interests[rows[i].ID]
		rows[i].Interest = &vote
		direction := 0
		switch vote.Choice {
		case "want":
			direction = 1
		case "skip":
			direction = -1
		default:
			continue
		}
		for k := range tags(rows[i].Summary) {
			if frequency[k]*10 > len(rows) || (vote.Scope != "" && vote.Scope != k.kind) {
				continue
			}
			v := signals[k]
			v.net += direction
			v.count++
			signals[k] = v
		}
	}
	if len(signals) == 0 {
		return
	}
	for i := range rows {
		r := &rows[i]
		if r.Interest.Choice != "" {
			continue
		}
		var cast, genre evidence
		for k := range tags(r.Summary) {
			v := signals[k]
			bucket := &genre
			if k.kind == "cast" {
				bucket = &cast
			}
			bucket.net += v.net
			bucket.count += v.count
		}
		// Shrink sparse evidence and cap the combined effect below one point.
		delta := 0.5*float64(cast.net)/float64(1+cast.count) + 0.25*float64(genre.net)/float64(1+genre.count)
		r.Score += delta
		if delta > 0 {
			r.Why = append(r.Why, "与你想看的候选有相似演员或题材")
		}
		if delta < 0 {
			r.Why = append(r.Why, "与标记没兴趣的候选相似，降低推荐顺序")
		}
	}
}
