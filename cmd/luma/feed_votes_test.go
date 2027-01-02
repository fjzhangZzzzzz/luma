package main

import (
	"fmt"
	"testing"
)

func TestFeedCompletesMissingVotes(t *testing.T) {
	const full = `,{"source":"A","score":1},{"source":"B","score":2},{"source":"C","score":3},
	{"source":"D","score":4},{"source":"E","score":5},{"source":"F","score":6},{"source":"G","score":7}`
	for _, tc := range []struct {
		name, status, initial, extra, incoming string
		wantVotes, wantEvents                  int
	}{
		{"missing", "pending", "", "", "8.2", 50, 1},
		{"full", "pending", "", full, "8.2", 50, 1},
		{"zero", "pending", `,"votes":0`, "", "8.2", 0, 0},
		{"known", "pending", `,"votes":49`, "", "8.2", 49, 0},
		{"changed score", "pending", "", "", "8.200001", -1, 0},
		{"approved", "approved", "", "", "8.2", -1, 0},
		{"archived", "archived", "", "", "8.2", -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := openStore(":memory:", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err = initQueue(db); err != nil {
				t.Fatal(err)
			}
			rule := ratingRule{"Survey", 8.2, 50}
			initial := fmt.Sprintf(`[{"code":"TEST-1","ratings":[{"source":"Survey","score":8.2%s}%s]}]`, tc.initial, tc.extra)
			if err = importFeed(db, []byte(initial), rule); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("UPDATE candidates SET status=?", tc.status); err != nil {
				t.Fatal(err)
			}
			update := fmt.Sprintf(`[{"code":"TEST-1","ratings":[{"source":"sURVEY","score":%s,"votes":50}]}]`, tc.incoming)
			for range 2 {
				if err = importFeed(db, []byte(update), rule); err != nil {
					t.Fatal(err)
				}
				var status, source string
				var score float64
				var count, votes, events int
				var qualified bool
				err = db.QueryRow(`SELECT status,qualified,json_array_length(features,'$.ratings'),
					json_extract(features,'$.ratings[0].source'),json_extract(features,'$.ratings[0].score'),
					coalesce(json_extract(features,'$.ratings[0].votes'),-1),
					(SELECT count(*) FROM candidate_events WHERE candidate=c.id AND action='rating-qualified')
					FROM candidates c JOIN candidate_features ON candidate=c.id WHERE code='TEST-1'`).
					Scan(&status, &qualified, &count, &source, &score, &votes, &events)
				if err != nil {
					t.Fatal(err)
				}
				wantCount := 1
				if tc.extra != "" {
					wantCount = 8
				}
				if count != wantCount || source != "Survey" || score != 8.2 || votes != tc.wantVotes {
					t.Errorf("ratings=%d source=%s score=%g votes=%d, want %d votes", count, source, score, votes, tc.wantVotes)
				}
				if status != tc.status || qualified != (tc.wantEvents == 1) || events != tc.wantEvents {
					t.Errorf("status=%s qualified=%t events=%d, want %d events", status, qualified, events, tc.wantEvents)
				}
			}
		})
	}
}
