package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRatingRuleFeedAndPlan(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	var rules ratingRules
	if err = rules.Set("Survey:8.2:50"); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(code, status string, qualified bool, events int) {
		t.Helper()
		var gotStatus string
		var gotQualified bool
		var n int
		if err := db.QueryRow(`SELECT status,qualified,(SELECT COUNT(*) FROM candidate_events WHERE candidate=c.id AND action='rating-qualified') FROM candidates c WHERE code=?`, code).Scan(&gotStatus, &gotQualified, &n); err != nil {
			t.Fatal(err)
		}
		if gotStatus != status || gotQualified != qualified || n != events {
			t.Fatalf("%s got status=%s qualified=%t audit=%d", code, gotStatus, gotQualified, n)
		}
	}
	if err = importFeed(db, []byte(`[
 {"code":"RR-1","height":720,"ratings":[{"source":"Survey","score":10,"votes":100}]},
 {"code":"RR-2","plot":"keep this"},
 {"code":"RR-3"},{"code":"RR-4"}
 ]`)); err != nil {
		t.Fatal(err)
	}
	check("RR-1", "pending", false, 0)
	exec("UPDATE candidates SET status='approved' WHERE code='RR-3'; UPDATE candidates SET status='archived' WHERE code='RR-4'")
	const feed = `[
 {"code":"RR-1","ratings":[{"source":"Survey","score":10,"votes":100}]},
 {"code":"rr_2","plot":"ignore replacement","ratings":[{"source":"sURVEY","score":8.2,"votes":50}]},
 {"code":"RR-3","ratings":[{"source":"Survey","score":10,"votes":999}]},
 {"code":"RR-4","ratings":[{"source":"Survey","score":10,"votes":999}]},
 {"code":"RR-5","height":720,"ratings":[{"source":"Survey","score":8.3,"votes":51}]},
 {"code":"RR-6","ratings":[{"source":"Survey","score":10}]},
 {"code":"RR-7","qualified":true,"height":720,"ratings":[{"source":"Survey","score":10,"votes":49},{"source":"Other","score":10,"votes":500}]},
 {"code":"RR-8","ratings":[{"source":"Survey","score":8.19,"votes":500}]},
 {"code":"RR-9","ratings":[{"source":"Other","score":10,"votes":500}]}
 ]`
	for _, data := range []string{feed, feed, `[
 {"code":"RR-2","ratings":[{"source":"Survey","score":1,"votes":1}]},
 {"code":"RR-7","ratings":[{"source":"Survey","score":10,"votes":500}]}
 ]`} {
		if err = importFeed(db, []byte(data), rules...); err != nil {
			t.Fatal(err)
		}
	}
	check("RR-1", "pending", false, 0)
	check("RR-2", "pending", true, 1)
	check("RR-3", "approved", false, 0)
	check("RR-4", "archived", false, 0)
	check("RR-5", "pending", true, 1)
	for _, code := range []string{"RR-6", "RR-7", "RR-8", "RR-9"} {
		check(code, "pending", false, 0)
	}
	var plot string
	var score float64
	var votes int
	if err = db.QueryRow(`SELECT json_extract(features,'$.plot'),json_extract(features,'$.ratings[0].score') FROM candidate_features JOIN candidates ON id=candidate WHERE code='RR-2'`).Scan(&plot, &score); err != nil || plot != "keep this" || score != 8.2 {
		t.Fatal("original evidence changed", err)
	}
	if err = db.QueryRow(`SELECT json_extract(features,'$.ratings[0].votes') FROM candidate_features JOIN candidates ON id=candidate WHERE code='RR-7'`).Scan(&votes); err != nil || votes != 49 {
		t.Fatal("previously rejected evidence changed", err)
	}
	mux := http.NewServeMux()
	if err = registerQueue(mux, db); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/queue", nil))
	var queue []queueItem
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &queue) != nil {
		t.Fatal("queue unavailable")
	}
	var matched, blocked bool
	for _, q := range queue {
		switch q.Code {
		case "RR-5":
			matched = q.Qualified && q.Status == "pending" && q.Suggestion == "approve"
			for _, part := range []string{"Survey", "8.3", "8.2", "51", "50"} {
				if !strings.Contains(q.Reason, part) {
					t.Fatalf("missing %s from %s", part, q.Reason)
				}
			}
		case "RR-7":
			blocked = !q.Qualified && q.Status == "pending" && q.Suggestion == "archive" && !strings.Contains(q.Reason, "Survey")
		}
	}
	if !matched || !blocked {
		t.Fatal("queue ignored scoring policy")
	}
	exec(versionsDDL)
	exec(`INSERT INTO plan_versions VALUES ('RR-1','default','mkv',720,1),('RR-5','matched','mkv',720,0),('RR-7','insufficient','mkv',720,1)`)
	if p, err := readPlan(db); err != nil || len(p) != 1 || p[0].Code != "RR-3" {
		t.Fatal("rule bypassed review", p, err)
	}
	exec("UPDATE candidates SET status='approved' WHERE code IN ('RR-1','RR-5','RR-7')")
	plan, err := readPlan(db)
	if err != nil || len(plan) != 4 {
		t.Fatal(plan, err)
	}
	for _, p := range plan {
		if p.Code == "RR-5" {
			if p.Blocked || p.Height != 720 || p.SourceID != "matched" || p.Target != "RR-5.mkv" {
				t.Fatal(p)
			}
		} else if !p.Blocked {
			t.Fatal("unexpected 720p exception", p)
		}
	}
}

func TestRatingRuleAuditRollback(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	var rules ratingRules
	if err = rules.Set("Survey:8.2:50"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TRIGGER fail_rating BEFORE INSERT ON candidate_events WHEN NEW.action='rating-qualified' BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[{"code":"RR-1"},{"code":"RR-2","ratings":[{"source":"Survey","score":9,"votes":50}]}]`), rules...); err == nil {
		t.Fatal("missing qualification audit")
	}
	var n int
	if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM candidates)+(SELECT COUNT(*) FROM candidate_features)+(SELECT COUNT(*) FROM candidate_events)+(SELECT COUNT(*) FROM rating_matches)").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial import", n, err)
	}
}

func TestRatingRuleZeroVotes(t *testing.T) {
	var rules ratingRules
	if err := rules.Set("Survey:0:0"); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[{"code":"RR-1","ratings":[{"source":"Survey","score":0}]},{"code":"RR-2","ratings":[{"source":"Survey","score":0,"votes":0}]}]`), rules...); err != nil {
		t.Fatal(err)
	}
	var code string
	if err = db.QueryRow("SELECT group_concat(code) FROM candidates WHERE qualified=1").Scan(&code); err != nil || code != "RR-2" {
		t.Fatal("missing votes treated as zero", code, err)
	}
}

func TestScoreOnlyRule(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	var rules ratingRules
	if rules.Set("Survey:8.5:any") != nil || rules.Set("Panel:8.5:0") != nil {
		t.Fatal("rules")
	}
	if importFeed(db, []byte(`[
 {"code":"RR-1","height":720,"ratings":[{"source":"Survey","score":8.5}]},
 {"code":"RR-2","height":720,"ratings":[{"source":"Survey","score":8.4}]},
 {"code":"RR-3","height":720,"ratings":[{"source":"Panel","score":9}]}
 ]`), rules...) != nil {
		t.Fatal("import")
	}
	var codes string
	if err = db.QueryRow("SELECT group_concat(code) FROM candidates WHERE qualified=1").Scan(&codes); err != nil || codes != "RR-1" {
		t.Fatal("incorrect matches")
	}
}
