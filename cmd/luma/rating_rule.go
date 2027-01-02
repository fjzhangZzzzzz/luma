package main

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type ratingRule struct {
	source string
	score  float64
	votes  int
}
type ratingRules []ratingRule

var ruleScore = regexp.MustCompile(`^(?:[0-9]|10)(?:[.][0-9]{1,6})?$`)
var ruleVotes = regexp.MustCompile(`^[0-9]{1,10}$`)

func (r *ratingRules) String() string { return fmt.Sprint([]ratingRule(*r)) }
func (r *ratingRules) Set(value string) error {
	parts := strings.Split(value, ":")
	invalid := errors.New("expected unique SOURCE:SCORE:VOTES with score 0-10 and nonnegative integer votes or any")
	if len(parts) != 3 || !ratingSource.MatchString(parts[0]) || !ruleScore.MatchString(parts[1]) || (parts[2] != "any" && !ruleVotes.MatchString(parts[2])) {
		return invalid
	}
	score, err := strconv.ParseFloat(parts[1], 64)
	if err != nil || score > 10 {
		return invalid
	}
	votes := int64(-1)
	if parts[2] != "any" {
		votes, err = strconv.ParseInt(parts[2], 10, 32)
	}
	if err != nil {
		return invalid
	}
	for _, rule := range *r {
		if strings.EqualFold(rule.source, parts[0]) {
			return invalid
		}
	}
	*r = append(*r, ratingRule{parts[0], score, int(votes)})
	return nil
}

// Used for new feed evidence and explicit rechecks of stored ratings.
// Approval, dispatch and file selection remain separate operations.
func qualifyRating(tx *sql.Tx, code string, ratings candidateRatings, rules ratingRules) error {
	for _, rule := range rules {
		for _, rating := range ratings {
			if !strings.EqualFold(rule.source, rating.Source) || rating.Score < rule.score || (rule.votes >= 0 && (rating.Votes == nil || *rating.Votes < rule.votes)) {
				continue
			}
			var id int64
			err := tx.QueryRow("UPDATE candidates SET qualified=1 WHERE code=? AND status='pending' AND qualified=0 RETURNING id", code).Scan(&id)
			if err == sql.ErrNoRows {
				return nil
			}
			if err != nil {
				return err
			}
			reason := fmt.Sprintf("%s 评分 %g（门槛 %g），不限评价人数", rating.Source, rating.Score, rule.score)
			if rule.votes >= 0 {
				reason = fmt.Sprintf("%s 评分 %g（门槛 %g），%d 人评价（至少 %d 人）", rating.Source, rating.Score, rule.score, *rating.Votes, rule.votes)
			}
			if _, err = tx.Exec("INSERT INTO rating_matches(candidate,reason) VALUES(?,?)", id, reason); err != nil {
				return err
			}
			result, err := tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(?,'rating-qualified','pending',?)", id, time.Now().UnixMilli())
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return errFeed
			}
			return nil
		}
	}
	return nil
}
