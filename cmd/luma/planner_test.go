package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanner(t *testing.T) {
	db, e := openStore(":memory:", []item{{ID: "dup", Name: "zz_5.mp4"}})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	mux := http.NewServeMux()
	if e = registerQueue(mux, db); e != nil {
		t.Fatal(e)
	}
	registerPlanner(mux, db)
	if e = importFeed(db, []byte(`[{"code":"ZZ-1","story":true},{"code":"ZZ-2"},{"code":"ZZ-3","qualified":true},{"code":"ZZ-4"},{"code":"ZZ-5"},{"code":"ZZ-6"},{"code":"ZZ-7"},{"code":"CON"},{"code":"ZZ-9"},{"code":"ZZ-10"}]`)); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE candidates SET status='approved' WHERE id<=8; UPDATE candidates SET status='archived' WHERE id=9"); e != nil {
		t.Fatal(e)
	}
	get := func() []planEntry {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/plan", nil))
		var p []planEntry
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p) != 8 {
			t.Fatalf("unexpected plan %d %s", w.Code, w.Body)
		}
		return p
	}
	for _, p := range get() {
		if !p.Blocked || p.Target != "" || p.Reason == "" {
			t.Fatal(p)
		}
	}
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("versions.json", `[
 {"code":"ZZ-1","sourceId":"a","ext":"mp4","height":2160,"subtitles":false},
 {"code":"zz_1","sourceId":"b","ext":".MKV","height":1080,"subtitles":true},
 {"code":"ZZ-1","sourceId":"b","ext":"mkv","height":1080,"subtitles":true},
 {"code":"ZZ-2","sourceId":"c","ext":"mp4","height":2160,"subtitles":false},
 {"code":"ZZ-2","sourceId":"d","ext":"mkv","height":1080,"subtitles":true},
 {"code":"ZZ-3","sourceId":"e","ext":"mp4","height":720,"subtitles":false},
 {"code":"ZZ-4","sourceId":"f","ext":"mp4","height":720,"subtitles":true},
 {"code":"ZZ-5","sourceId":"g","ext":"mkv","height":1080,"subtitles":true},
 {"code":"ZZ-6","sourceId":"h","ext":"mkv","height":1080,"subtitles":true},
 {"code":"ZZ-7","sourceId":"h","ext":"mkv","height":1080,"subtitles":true}
 ]`)
	if e = importVersions(db, root); e != nil {
		t.Fatal(e)
	}
	p := get()
	for i, id := range []string{"b", "c", "e"} {
		if p[i].SourceID != id || p[i].Blocked || p[i].Target == "" {
			t.Fatal(p[i])
		}
	}
	if p[0].Target != "ZZ-1.mkv" || !p[0].Subtitles || p[1].Height != 2160 {
		t.Fatal("selection")
	}
	for i, reason := range []string{"画质", "已有", "冲突", "冲突", "不安全"} {
		q := p[i+3]
		if !q.Blocked || !strings.Contains(q.Reason, reason) || q.Target != "" || q.SourceID != "" {
			t.Fatal(q)
		}
	}
	for _, invalid := range []string{
		`[{"code":"ZZ-4","sourceId":"http://example.invalid/secret","ext":"mp4","height":1080,"subtitles":false}]`,
		`[{"code":"ZZ-4","sourceId":"../file","ext":"mkv","height":1080,"subtitles":false}]`,
		`[{"code":"ZZ-4","sourceId":"s","ext":"../x.mp4","height":1080,"subtitles":false}]`,
		`[{"code":"ZZ-4","sourceId":"s","ext":"mp4","height":1080,"subtitles":false,"url":"secret"}]`,
		`[{"code":"ZZ-4","sourceId":"s","ext":"mp4","height":1080}]`,
		`[{"code":"ZZ-4","sourceId":"s","ext":"mp4","height":1080,"subtitles":true}] {}`,
	} {
		write("z.json", invalid)
		if e = importVersions(db, root); e == nil || strings.Contains(e.Error(), "secret") {
			t.Fatal("unsafe import")
		}
		if q := get(); q[0].Target != "ZZ-1.mkv" || !q[3].Blocked {
			t.Fatal("partial snapshot committed")
		}
	}
	if e = importVersions(db, t.TempDir()); e != nil {
		t.Fatal(e)
	}
	if !get()[0].Blocked {
		t.Fatal("stale sources")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/plan", nil))
	if w.Code != 405 {
		t.Fatal("writable plan")
	}
}

func TestCloudOwnedPrivateOnly(t *testing.T) {
	for _, private := range []bool{true, false} {
		items := []item{{ID: "cloud", Name: "[DEMO-123] description.mp4", Source: "OpenList"}, {ID: "local", Name: "[DEMO-234] description.mkv", Source: "Local"}, {ID: "ambiguous", Name: "DEMO-345 DEMO-456.mp4", Source: "OpenList"}}
		db, e := openScopedStore(":memory:", items, private)
		if e != nil {
			t.Fatal(e)
		}
		defer db.Close()
		if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"DEMO-123"},{"code":"DEMO-234"},{"code":"DEMO-345"}]`)) != nil {
			t.Fatal("feed")
		}
		if _, e = db.Exec("UPDATE candidates SET status='approved';" + versionsDDL + `; INSERT INTO plan_versions VALUES('DEMO-123','a','mp4',1080,0),('DEMO-234','b','mkv',1080,0),('DEMO-345','c','mp4',1080,0)`); e != nil {
			t.Fatal(e)
		}
		plans, e := readPlan(db)
		if e != nil || len(plans) != 3 || plans[0].Blocked != private || plans[1].Blocked || plans[2].Blocked {
			t.Fatal("wrong duplicate filter", e)
		}
		if _, e = db.Exec("UPDATE candidates SET status='archived'"); e != nil {
			t.Fatal(e)
		}
		hidden, e := recommendationExclusions(db, items)
		if e != nil || hidden["cloud"] != private || hidden["local"] || hidden["ambiguous"] {
			t.Fatal("wrong exclusion", e)
		}
	}
}

func TestIndexHintsIsolation(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"DEMO-123"}]`)) != nil {
		t.Fatal("候选")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.torznab.xml")
	const item = `<item><title>DEMO-123 1080p 中文字幕</title><torznab:attr xmlns:torznab="http://torznab.com/schemas/2015/feed" name="size" value="4294967296"/><link>https://example.invalid/private</link></item>`
	xml := `<rss><channel>` + item + item + `<item><title>DEMO-123 2160p</title><size>1</size><size>2</size></item><item><title>DEMO-123 DEMO-456</title></item></channel></rss>`
	if os.WriteFile(file, []byte(xml), 0600) != nil || refreshLocalVersions(db, dir) != nil {
		t.Fatal("导入")
	}
	rows, err := rankedShortlist(db, nil, nil, true)
	if err != nil || len(rows) != 1 || rows[0].Version != nil || rows[0].Summary == nil {
		t.Fatal("线索改变规划", err)
	}
	hints := rows[0].Summary.IndexHints
	if len(hints) != 2 || hints[0].Height != 2160 || hints[0].Bytes != 0 || hints[1].Bytes != 4294967296 || !hints[1].Subtitles {
		t.Fatal("线索解析", hints)
	}
	if _, err = db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	plans, err := readPlan(db)
	if err != nil || len(plans) != 1 || !plans[0].Blocked || plans[0].SourceID != "" {
		t.Fatal("索引不能派发")
	}
	if os.WriteFile(file, []byte("<rss>"), 0600) != nil || refreshLocalVersions(db, dir) == nil {
		t.Fatal("损坏索引")
	}
	var n int
	if db.QueryRow("SELECT count(*) FROM temp.index_hints").Scan(&n) != nil || n != 0 {
		t.Fatal("残留的索引线索")
	}
}

func TestPublicIndexHints(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(hintsDDL); err != nil {
		t.Fatal(err)
	}
	const xml = `<rss xmlns:nyaa="https://sukebei.nyaa.si/xmlns/nyaa"><channel>
 <item><title>DEMO-123 1080p</title><nyaa:size>3.4 GiB</nyaa:size><link>https://example.invalid</link></item>
 <item><title>DEMO-123</title><nyaa:size>secret</nyaa:size></item>
 <item><title>DEMO-999</title></item></channel></rss>`
	if storeIndexHints(tx, []byte(xml), "DEMO-123") != nil {
		t.Fatal("解析失败")
	}
	hints, err := readHints(tx)
	rows := hints["DEMO-123"]
	if err != nil || len(hints) != 1 || len(rows) != 2 || rows[0].Bytes != 0 || rows[0].Approx != "3.4 GiB" || rows[1].Approx != "" {
		t.Fatal("隔离或估算错误")
	}
	if publicCode.MatchString("DEMO-123&key=1") || validDiscoveryURL(publicRSS+"DEMO-123") {
		t.Fatal("通用订阅边界扩大")
	}
}

func TestPublicSampleHistory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "db.sqlite")
	db, err := openStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = restorePublicSamples(db); err != nil {
		t.Fatal(err)
	}
	const feed = `<rss><channel><item><title>DEMO-123 1080p</title><size>123456</size><link>https://example.invalid/private</link></item></channel></rss>`
	replace := func(code, xml string, valid bool) {
		t.Helper()
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		e = replacePublicSample(tx, []byte(xml), code)
		if (e == nil) != valid {
			t.Fatal("解析结果", e)
		}
		if valid && tx.Commit() != nil {
			t.Fatal("提交失败")
		}
	}
	replace("DEMO-123", feed, true)
	replace("DEMO-456", strings.Replace(feed, "123 ", "456 ", 1), true)
	replace("DEMO-123", "<rss>", false)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	read := func() map[string][]indexHint {
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		out, e := readHints(tx)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	if len(read()) != 0 {
		t.Fatal("未启用时加载了缓存")
	}
	if err = restorePublicSamples(db); err != nil {
		t.Fatal(err)
	}
	hints := read()
	if len(hints) != 2 || len(hints["DEMO-123"]) != 1 || hints["DEMO-123"][0].Bytes != 123456 || hints["DEMO-123"][0].Checked <= 0 {
		t.Fatal("重启丢失标注")
	}
	replace("DEMO-123", "<rss><channel/></rss>", true)
	if len(read()) != 1 || len(read()["DEMO-456"]) != 1 {
		t.Fatal("空结果影响其他作品")
	}
	empty := func() map[string]int64 {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		result, err := emptySampleTimes(tx)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if m := empty(); len(m) != 1 || m["DEMO-123"] <= 0 {
		t.Fatal("未命中时间缺失或混入其他编号")
	}
	if _, err = db.Exec("UPDATE public_samples SET checked=unixepoch()-604801 WHERE code='DEMO-123'"); err != nil || len(empty()) != 0 {
		t.Fatal("未命中提示没有过期", err)
	}
	checks, e := publicChecks(db)
	var cards [3]feedCandidate
	cards[0].Code = "DEMO-123"
	cards[1].Code = "DEMO-456"
	cards[2].Code = "DEMO-789"
	if e != nil || pickSample(cards[:], checks, nil) != "DEMO-789" {
		t.Fatal("重复查询已检查的作品")
	}
	if _, e = db.Exec("UPDATE temp.index_hints SET checked=unixepoch()-604801"); e != nil || len(read()) != 0 {
		t.Fatal("仍显示过期线索")
	}
}

func TestGroupPreservesOtherEvidence(t *testing.T) {
	db, err := openStore(filepath.Join(t.TempDir(), "db.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = restorePublicSamples(db); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO public_samples VALUES('OLD-111',42,'[[720,0,0,0,1,1024,0]]'),('KEEP-333',43,'[[1080,0,0,0,1,2048,0]]')"); err != nil {
		t.Fatal(err)
	}
	data := []byte(`<rss><channel><item><title>NEW-222 1080p</title></item><item><title>KEEP-333 720p</title></item><item><title>OTHER-555 720p</title></item></channel></rss>`)
	err = saveHintGroup(tx, data, []string{"OLD-111", "NEW-222", "KEEP-333", "NONE-444"}, map[string]bool{"NEW-222": true, "KEEP-333": true}, "NEW-222", indexRecord{}, fileEvidence{})
	if err != nil {
		t.Fatal(err)
	}
	var good bool
	err = tx.QueryRow("SELECT count(*)=4 AND sum(checked IN (42,43))=2 AND sum(code='NEW-222' AND json_array_length(hints)=1)=1 AND sum(code='NONE-444' AND hints='[]')=1 FROM public_samples").Scan(&good)
	if err != nil || !good {
		t.Fatal("分组隔离失败", err)
	}
}
