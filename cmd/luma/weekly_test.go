package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWeeklyRatings(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	data := `{"code":"TEST-123","title":"甲","score":{"value":4.5,"count":120}}
{"code":"TEST-124","title":"乙","score":{"value":4.5,"count":121}}
{"code":"TEST-125","title":"丙","score":{"value":5,"count":0}}
{"code":"TEST-126","title":"丁","score":{"value":7,"count":1}}`
	for range 2 {
		top, e := importWeekly(db, []byte(data))
		if top != "TEST-124" || e != nil {
			t.Fatal("同分时人数优先", e)
		}
	}
	if _, err := saveWeekly(db, []byte(data), true, true); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	scores, err := weeklySnapshot(tx)
	tx.Rollback()
	if err != nil || len(scores) != 2 || scores["TEST-123"] == nil || !scores["TEST-123"].Lookup {
		t.Fatal("周榜快照", err)
	}
	calls := 0
	meta := localInsights(weeklyVersions(http.NotFoundHandler(), db, "", false, func(ctx context.Context, code string) ([]byte, error) {
		calls++
		if code != "TEST-123" {
			t.Fatal("错误的查询编号")
		}
		return []byte(`<movie><actor><name>甲</name></actor><genre>剧情</genre><plot>简介</plot></movie>`), nil
	}))
	for _, pair := range []struct {
		body string
		want int
	}{{"999", 404}, {"1", 204}, {"1", 429}} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/review/public-metadata", strings.NewReader(pair.body))
		req.Header.Set("Origin", "http://127.0.0.1:18096")
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:9000"
		w := httptest.NewRecorder()
		meta.ServeHTTP(w, req)
		if w.Code != pair.want {
			t.Fatal(w.Code, pair.want)
		}
	}
	var saved string
	if calls != 1 || db.QueryRow("SELECT features FROM candidate_features WHERE candidate=1").Scan(&saved) != nil || !strings.Contains(saved, "Javinizer") || !strings.Contains(saved, "简介") || !strings.Contains(saved, "JavDB") {
		t.Fatal("未合并周榜资料")
	}
	if _, err = db.Exec("UPDATE temp.weekly_public SET checked=0"); err != nil {
		t.Fatal(err)
	}
	h := localInsights(weeklyVersions(http.NotFoundHandler(), db, "module", false, nil))
	for body, want := range map[string]int{"1": 404, "1" + strings.Repeat(" ", 128) + "2": 400} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/review/public-versions", strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:18096")
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "127.0.0.1:9000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, want)
		}
	}
	var n int
	if e := db.QueryRow(`SELECT count(*) FROM candidates c JOIN candidate_features f ON c.id=f.candidate WHERE qualified=0 AND height=0 AND json_extract(features,'$.ratings[0].score')=9 AND json_extract(features,'$.ratings[0].votes')>=120 AND json_extract(features,'$.ratings[0].source')='JavDB'`).Scan(&n); e != nil || n != 2 {
		t.Fatal("评分来源或人数错误", n, e)
	}
	if _, e := importWeekly(db, []byte(strings.Replace(data, "乙", "乙\n", 1))); e == nil {
		t.Fatal("不完整榜单")
	}
}
