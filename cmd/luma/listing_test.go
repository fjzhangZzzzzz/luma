package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const listingCardFixture = `<div class="video">
	<a href="/detail/TEST-999"><img src="/cover.jpg">
	<div class="id">TEST-123</div>
	<div class="title">Sun &amp; Moon</div>
	<div class="score">(8.4)</div></a></div>`

func TestListingJSON(t *testing.T) {
	page := `<div class="id">TEST-777</div>
	<script>let card = '<div class="video"><div class="id">TEST-888</div><div class="title">Fake</div></div>'</script>` +
		listingCardFixture + `<div class="video"><div class="id">TEST-456</div><div class="title">海岸</div></div>`
	data, err := listingJSON([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"TEST-777", "TEST-888", "TEST-999", "cover.jpg"} {
		if bytes.Contains(data, []byte(unwanted)) {
			t.Fatalf("unexpected content %q in candidates", unwanted)
		}
	}
	var got []feedCandidate
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d candidates, want 2", len(got))
	}
	if c := got[0]; c.Code != "TEST-123" || c.Title != "TEST-123 Sun & Moon" || len(c.Ratings) != 1 || c.Ratings[0].Score != 8.4 {
		t.Fatalf("unexpected rated candidate: %+v", c)
	}
	if c := got[1]; c.Code != "TEST-456" || c.Title != "TEST-456 海岸" || len(c.Ratings) != 0 {
		t.Fatalf("unexpected unrated candidate: %+v", c)
	}
}

func TestListingRejectsInvalidPages(t *testing.T) {
	for name, page := range map[string]string{
		"missing ID":    `<div class="video"><a href="/TEST-123"><div class="title">Sun</div></a></div>`,
		"invalid UTF-8": listingCardFixture + "\xff",
		"gate":          `<title>Access denied</title><form><input type="password"></form>`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := listingJSON([]byte(page)); err == nil {
				t.Fatal("accepted invalid page")
			}
		})
	}
}

func TestDiscoverListing(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/listing":
			io.WriteString(w, listingCardFixture)
		case "/restricted":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected secondary request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	err = discoverListing(t.Context(), db, srv.URL+"/restricted")
	if !errors.Is(err, errDiscovery) || discoveryFailure("listing", err) != "listing:restricted" {
		t.Fatalf("unexpected 403 classification: %v", err)
	}
	for range 2 {
		if err := discoverListing(t.Context(), db, srv.URL+"/listing"); err != nil {
			t.Fatal(err)
		}
	}
	var code, status string
	var count, events int
	err = db.QueryRow(`SELECT min(code), min(status), count(*),
		(SELECT count(*) FROM candidate_events) FROM candidates`).Scan(&code, &status, &count, &events)
	if err != nil || code != "TEST-123" || status != "pending" || count != 1 || events != 1 {
		t.Fatal(code, status, count, events, err)
	}
}

func TestListingPreviewBoundToPageAndQueue(t *testing.T) {
	db := advisorDB(t)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	plan, err := planListing(tx, listingCardFixture+listingCardFixture)
	if err != nil || len(plan.Items) != 1 || plan.Items[0].Height != 0 || plan.Items[0].Qualified || len(plan.Items[0].Ratings) != 1 {
		t.Fatal("unexpected preview", err)
	}
	changed, err := planListing(tx, listingCardFixture)
	if err != nil || changed.Preview == plan.Preview {
		t.Fatal("input change missed")
	}
	if _, err = insertCandidate(tx, plan.Items[0].queueInput); err != nil {
		t.Fatal(err)
	}
	again, err := planListing(tx, listingCardFixture+listingCardFixture)
	if err != nil || again.Preview == plan.Preview || len(again.Items) != 0 || again.Duplicates != 1 {
		t.Fatal("queue change missed")
	}
}

func TestChartDirectoryRefresh(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, []byte(`[{"code":"TEST-123","title":"TEST-123","height":1080}]`)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, page string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(page), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.htm", "unavailable")
	write("b.HTML", listingCardFixture)
	if !errors.Is(importCharts(db, dir), errFeed) {
		t.Fatal("missing partial failure")
	}
	write("a.htm", strings.ReplaceAll(listingCardFixture, "Sun &amp; Moon", "New title"))
	if err = importCharts(db, dir); err != nil {
		t.Fatal(err)
	}
	var count, height int
	var title string
	if err = db.QueryRow("SELECT count(*),title,height FROM candidates").Scan(&count, &title, &height); err != nil || count != 1 || !strings.Contains(title, "Sun & Moon") || height != 1080 {
		t.Fatalf("merge %d %q %d %v", count, title, height, err)
	}
	if _, err = db.Exec("UPDATE candidates SET status='archived',title=code"); err != nil {
		t.Fatal(err)
	}
	if err = importCharts(db, dir); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT title FROM candidates").Scan(&title); err != nil || title != "TEST-123" {
		t.Fatal("review changed")
	}
}

func TestPublisherCards(t *testing.T) {
	const link = `<a href="https://attackers.net/works/detail/test123">2160p</a>`
	const card = `<div class="c-card">` + link + link + `</div>`
	data, err := parseListing([]byte(card+card), publisherReleases)
	if err != nil {
		t.Fatal(err)
	}
	var rows []feedCandidate
	if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || rows[0].Code != "TEST-123" || rows[0].Height != 0 || rows[0].Title != "TEST-123" {
		t.Fatal("发行页只应提供去重后的编号")
	}
	if _, err := listingJSON([]byte(card)); err == nil {
		t.Fatal("普通榜单不能套用发行方格式")
	}
	for _, bad := range []string{link, "<template>" + card + "</template>", `<div class="c-card">` + link + `<a href="https://attackers.net/works/detail/demo123"></a></div>`, `<div class="c-card"><a href="https://other.invalid/works/detail/test123"></a></div>`} {
		if _, err := parseListing([]byte(bad), publisherReleases); err == nil {
			t.Fatal("接受了无效或冲突的卡片")
		}
	}
}

func TestPublisherTitles(t *testing.T) {
	for text, want := range map[string]string{
		"测试作品 2160p":               "TEST-123 测试作品 2160p",
		"https://invalid.example":  "TEST-123",
		"另一编号 OTHER-234":           "TEST-123",
		`冲突</p><p class="text">重复`: "TEST-123",
	} {
		data, err := parseListing([]byte(`<div class="c-card"><a href="https://attackers.net/works/detail/test123"><div class="hover__child"><p class="text">`+text+`</p></div></a><p class="name">其他字段</p></div>`), publisherReleases)
		if err != nil {
			t.Fatal(err)
		}
		var rows []feedCandidate
		if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || rows[0].Title != want || rows[0].Height != 0 {
			t.Fatal("标题或画质解析异常")
		}
	}
}

func TestPublisherBoundaries(t *testing.T) {
	var sources []string
	for endpoint := range publisherNames {
		sources = append(sources, endpoint)
	}
	for budget := 0; budget <= 4; budget++ {
		total := 0
		for _, endpoint := range sources {
			total += publisherQuota(sources, endpoint, budget)
		}
		if total != budget {
			t.Fatal(total)
		}
	}
	for _, endpoint := range sources {
		origin := publisherOrigin(endpoint)
		detail := origin + "/works/detail/test123"
		if !publicPublisherPage(detail) || !publicPublisherPage(endpoint) || publicPublisherPage(origin+".invalid/works/detail/test123") || publicPublisherPage(origin+"/private") {
			t.Fatal("代理范围异常")
		}
		card := []byte(`<div class="c-card"><a href="` + detail + `"></a></div>`)
		for _, source := range sources {
			_, err := parseListing(card, source)
			if (err == nil) != (source == endpoint) {
				t.Fatal("跨站作品关联异常")
			}
		}
	}
}
