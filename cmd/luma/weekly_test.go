package main

import (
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
	var n int
	if e := db.QueryRow(`SELECT count(*) FROM candidates c JOIN candidate_features f ON c.id=f.candidate WHERE qualified=0 AND height=0 AND json_extract(features,'$.ratings[0].score')=9 AND json_extract(features,'$.ratings[0].votes')>=120 AND json_extract(features,'$.ratings[0].source')='JavDB'`).Scan(&n); e != nil || n != 2 {
		t.Fatal("评分来源或人数错误", n, e)
	}
	if _, e := importWeekly(db, []byte(strings.Replace(data, "乙", "乙\n", 1))); e == nil {
		t.Fatal("不完整榜单")
	}
}
