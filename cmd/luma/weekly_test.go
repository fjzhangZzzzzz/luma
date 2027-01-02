package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestWeeklyConfirmedDelivery(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "private.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = saveWeekly(db, []byte(`{"code":"TEST-123","title":"甲","score":{"value":4.5,"count":120}}`), true, true)
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/list":
			fmt.Fprint(w, `{"code":200,"data":{"total":0,"content":[]}}`)
		case "/api/fs/add_offline_download":
			writes.Add(1)
			fmt.Fprint(w, `{"code":200,"data":{"tasks":[{"id":"test-task"}]}}`)
		default:
			t.Error("意外访问")
		}
	}))
	defer srv.Close()
	x, err := offlineCloud(&previewSource{base: srv.URL, dir: "/incoming", token: "reader"}, "writer", 1)
	if err != nil {
		t.Fatal(err)
	}
	draft, ok := packagePreview("TEST-123", strings.Repeat("a", 40), fileEvidence{filename: "TEST-123.mkv", Videos: 1, VideoBytes: 4294967296, packageSize: 4294967296})
	if !ok {
		t.Fatal("版本无效")
	}
	var f delivery
	for _, f = range draft.files {
	}
	var id int64
	if err = db.QueryRow("SELECT id FROM candidates WHERE code='TEST-123'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	o := weeklyOffer{id: id, code: "TEST-123", file: f, until: time.Now().Add(time.Minute)}
	send := func(want int) {
		r := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"id":%d,"confirm":true,"token":"ok"}`, id)))
		if got := x.confirmWeekly(r, db, map[string]weeklyOffer{"ok": o}); got != want {
			t.Fatalf("提交状态 %d 希望 %d", got, want)
		}
	}
	x.budget = offlineBudget{1, 1, 1}
	send(429)
	x.budget.bytes = f.Bytes
	if _, err = db.Exec("INSERT INTO candidate_interest(candidate,choice,version) VALUES(?,'skip',1)", id); err != nil {
		t.Fatal(err)
	}
	send(409)
	if _, err = db.Exec("DELETE FROM candidate_interest"); err != nil {
		t.Fatal(err)
	}
	send(204)
	send(409)
	if writes.Load() != 1 {
		t.Fatal("重复提交")
	}
}

func TestWeeklyOwned(t *testing.T) {
	db, e := openStore(":memory:", []item{{ID: "dup", Name: "TEST-123.mp4"}})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = saveWeekly(db, []byte(`{"code":"TEST-123","title":"甲","score":{"value":4.5,"count":120}}`), true, true); e != nil {
		t.Fatal(e)
	}
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	var id int64
	if e = tx.QueryRow("SELECT id FROM candidates WHERE code='TEST-123'").Scan(&id); e != nil {
		t.Fatal(e)
	}
	reason, e := weeklyBlock(tx, id, "TEST-123")
	if e != nil || reason != "媒体库已有相同编号" {
		t.Fatal(reason, e)
	}
}
