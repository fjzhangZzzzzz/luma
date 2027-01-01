package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeed(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	root := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); e != nil {
			t.Fatal(e)
		}
	}
	count := func(want int) {
		t.Helper()
		var items, events int
		if e := db.QueryRow("SELECT (SELECT count(*) FROM candidates),(SELECT count(*) FROM candidate_events WHERE action='import')").Scan(&items, &events); e != nil || items != want || events != want {
			t.Fatalf("counts: %d %d, %v", items, events, e)
		}
	}
	write(".hidden.json", "not-json")
	write("skip.txt", "not-json")
	const original = `[{"code":" test_1 ","title":"演示","height":720,"classic":true},{"code":"TEST-1"}]`
	write("a.json", original)
	write("b.JSON", `[{"code":"test 1","title":"changed"},{"code":"EX-2"}]`)
	if e = importFeeds(db, root); e != nil {
		t.Fatal(e)
	}
	count(2)
	if _, e = db.Exec("UPDATE candidates SET status='approved' WHERE code='TEST-1'"); e != nil {
		t.Fatal(e)
	}
	if e = importFeeds(db, root); e != nil {
		t.Fatal(e)
	}
	count(2)
	var title, status string
	if e = db.QueryRow("SELECT title,status FROM candidates WHERE code='TEST-1'").Scan(&title, &status); e != nil || title != "演示" || status != "approved" {
		t.Fatal("review overwritten")
	}
	if b, e := os.ReadFile(filepath.Join(root, "a.json")); e != nil || string(b) != original {
		t.Fatal("input changed")
	}
	for _, bad := range []string{
		"null", "{}", "[null]", `[{"code":"3"},{"code":"../invalid"}]`, `[{"code":"3"}] []`,
		`[{"code":"3"},{"url":"https://example.invalid/secret"}]`, `[{"code":"3"}`,
		"[" + strings.Repeat(`{"code":"3"},`, 10000) + `{"code":"4"}]`,
		"[]" + strings.Repeat(" ", 4<<20), "[]\xff",
	} {
		write("c.json", bad)
		if e = importFeeds(db, root); e == nil || strings.Contains(e.Error(), "secret") {
			t.Fatal("failure not contained")
		}
		count(2)
	}
	if _, e = db.Exec(`CREATE TRIGGER stop_audit BEFORE INSERT ON candidate_events WHEN NEW.candidate=4 BEGIN SELECT RAISE(ABORT,'test'); END`); e != nil {
		t.Fatal(e)
	}
	write("c.json", `[{"code":"3"},{"code":"4"}]`)
	if importFeeds(db, root) == nil {
		t.Fatal("audit failure ignored")
	}
	count(2)
}

func TestFeedFeaturesAtomic(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{
		`"actors":[""]`,
		`"actors":["` + strings.Repeat("x", 129) + `"]`,
		`"genres":[` + strings.Repeat(`"x",`, 32) + `"y"]`,
		`"plot":"` + strings.Repeat("x", 4097) + `"`,
		`"plot":"https://example.invalid/secret"`,
		`"plot":"MAGNET:secret"`,
		`"genres":["private\nvalue"]`,
		`"unknown":"x"`,
	} {
		body := `[{"code":"ONE","actors":["A"]},{"code":"TWO",` + bad + `}]`
		if e = importFeed(db, []byte(body)); e == nil {
			t.Fatal("accepted invalid evidence")
		}
	}
	if _, e = db.Exec("CREATE TRIGGER fail_evidence BEFORE INSERT ON candidate_features BEGIN SELECT RAISE(ABORT,'test'); END"); e != nil {
		t.Fatal(e)
	}
	if e = importFeed(db, []byte(`[{"code":"ONE","actors":["A"]}]`)); e == nil {
		t.Fatal("feature storage failure ignored")
	}
	var n int
	if e = db.QueryRow("SELECT (SELECT count(*) FROM candidates)+(SELECT count(*) FROM candidate_features)+(SELECT count(*) FROM candidate_events)").Scan(&n); e != nil || n != 0 {
		t.Fatal("partial import")
	}
}

func TestRatingRuleFlags(t *testing.T) {
	var rules ratingRules
	for _, value := range []string{"Survey:8.3:60", "Panel:10:0"} {
		if err := rules.Set(value); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"survey:1:0", "bad name:8:10", "X:8", "X:8:1:2", "X:NaN:0", "X:10.01:99", "X:8:-1", "X:0:2147483648", "X:9:", "X:1e1:10"} {
		if rules.Set(value) == nil || len(rules) != 2 {
			t.Errorf("invalid rule accepted: %s", value)
		}
	}
}
