package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxCandidateNFOBytes = 1 << 20

func parseCandidateNFO(raw []byte) (candidateFeatures, error) {
	if len(raw) > maxCandidateNFOBytes || !utf8.Valid(raw) {
		return candidateFeatures{}, errCandidate
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	// Check the entire document, including directives inside ignored elements.
	d := xml.NewDecoder(bytes.NewReader(raw))
	depth, seen := 0, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return candidateFeatures{}, errCandidate
		}
		switch t := tok.(type) {
		case xml.Directive:
			return candidateFeatures{}, errCandidate
		case xml.StartElement:
			if depth >= 32 || depth == 0 && (seen || t.Name != (xml.Name{Local: "movie"})) {
				return candidateFeatures{}, errCandidate
			}
			seen = true
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return candidateFeatures{}, errCandidate
			}
		}
	}

	// Only named ratings carry provenance. Ignore the legacy movie/rating.
	var movie struct {
		Actors  []string `xml:"actor>name"`
		Genres  []string `xml:"genre"`
		Plot    string   `xml:"plot"`
		Ratings []struct {
			Name   string   `xml:"name,attr"`
			Max    *string  `xml:"max,attr"`
			Values []string `xml:"value"`
			Votes  []string `xml:"votes"`
		} `xml:"ratings>rating"`
	}
	if xml.Unmarshal(raw, &movie) != nil {
		return candidateFeatures{}, errCandidate
	}
	out := candidateFeatures{Actors: movie.Actors, Genres: movie.Genres, Plot: strings.Join(strings.Fields(movie.Plot), " ")}
	for _, names := range [][]string{out.Actors, out.Genres} {
		for i, name := range names {
			names[i] = strings.TrimSpace(name)
			if !feedPlain(names[i]) {
				return candidateFeatures{}, errCandidate
			}
		}
	}
	if !out.valid() || !feedPlain(out.Plot) {
		return candidateFeatures{}, errCandidate
	}
	var ratings candidateRatings
	for _, entry := range movie.Ratings {
		if len(entry.Values) != 1 || len(entry.Votes) > 1 {
			return candidateFeatures{}, errCandidate
		}
		maxScore := 10.0
		if entry.Max != nil {
			m, err := strconv.ParseFloat(strings.TrimSpace(*entry.Max), 64)
			if err != nil || !(m > 0) || math.IsInf(m, 1) {
				return candidateFeatures{}, errCandidate
			}
			maxScore = m
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(entry.Values[0]), 64)
		if err != nil || !(value >= 0 && value <= maxScore) {
			return candidateFeatures{}, errCandidate
		}
		r := candidateRating{Source: strings.TrimSpace(entry.Name), Score: value / maxScore * 10}
		if len(entry.Votes) == 1 {
			votes, err := strconv.Atoi(strings.TrimSpace(entry.Votes[0]))
			if err != nil {
				return candidateFeatures{}, errCandidate
			}
			r.Votes = &votes
		}
		ratings = append(ratings, r)
	}
	// Reuse the feed's source, duplicate, count and vote checks.
	if len(ratings) > 0 {
		encoded, err := json.Marshal(ratings)
		if err != nil || json.Unmarshal(encoded, &out.Ratings) != nil {
			return candidateFeatures{}, errCandidate
		}
	}
	return out, nil
}
