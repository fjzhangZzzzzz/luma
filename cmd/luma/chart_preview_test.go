package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChartBridge(t *testing.T) {
	dir := t.TempDir()
	chart, dest := filepath.Join(dir, "list"), filepath.Join(dir, "draft")
	if os.WriteFile(chart, []byte(listingCardFixture), 0600) != nil {
		t.Fatal("榜单")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/api/movies/TEST-123":
			fmt.Fprint(w, `{"id":"TEST-123","title":"TEST-123 测试","gid":"42","uc":"0"}`)
		case "/api/magnets/TEST-123?gid=42&uc=0":
			fmt.Fprintf(w, `[{"title":"TEST-123.mp4","link":"magnet:?xt=urn:btih:%s&dn=x"}]`, strings.Repeat("ab", 20))
		default:
			t.Error("意外请求", r.URL.Path)
		}
	}))
	defer server.Close()
	if chartPreview(chart, server.URL, dest) != nil {
		t.Fatal("查询")
	}
	x, e := loadReceiver(dest, &receiver{cloud: &previewSource{}}, 1)
	if e != nil || len(x.files) != 1 || len(x.versions) != 1 || x.versions[0].Height != 0 {
		t.Fatal("草案不得推断画质")
	}
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || applyChart(db, server.URL, []byte(listingCardFixture)) != nil {
		t.Fatal("在线榜单预览")
	}
	var count int
	if db.QueryRow("SELECT count(*) FROM temp.plan_versions JOIN candidates USING(code) WHERE plan_versions.height=0").Scan(&count) != nil || count != 1 {
		t.Fatal("版本未关联")
	}
	data, err := listingJSON([]byte(listingCardFixture))
	if err != nil || initQueue(db) != nil || importFeed(db, data) != nil || previewOfflineInventory(db, dest) != nil {
		t.Fatal("预览失败")
	}
}
func TestJavScrapeIdentity(t *testing.T) {
	d := t.TempDir()
	file := filepath.Join(d, "movie.nfo")
	for _, id := range []string{"TEST-123", "TEST-456", ""} {
		if os.WriteFile(file, []byte("<movie><id>"+id+"</id><title>测试</title><genre>测试</genre></movie>"), 0600) != nil {
			t.Fatal("写入")
		}
		if _, e := scrapedNFO(d, "TEST-123"); (e == nil) != (id == "TEST-123") {
			t.Fatal("作品核验", e)
		}
	}
}

func TestSavedBusPage(t *testing.T) {
	dir := t.TempDir()
	chart, page, dest := filepath.Join(dir, "chart"), filepath.Join(dir, "page"), filepath.Join(dir, "draft")
	if os.WriteFile(chart, []byte(listingCardFixture), 0600) != nil {
		t.Fatal("榜单")
	}
	html := `<script>ignored()</script><a href="magnet:?xt=urn:btih:` + strings.Repeat("bc", 20) + `&amp;dn=discard">TEST-123.mp4</a>`
	if os.WriteFile(page, []byte(html), 0600) != nil || chartPreview(chart, "html:"+page, dest) != nil {
		t.Fatal("页面")
	}
	b, e := os.ReadFile(dest)
	if e != nil || strings.Contains(string(b), "discard") || strings.Contains(string(b), "ignored") {
		t.Fatal("额外字段")
	}
	if chartPreview(chart, "html:"+page, dest) == nil {
		t.Fatal("覆盖")
	}
	if os.WriteFile(page, []byte(strings.ReplaceAll(html, "TEST-123", "TEST-789")), 0600) != nil || chartPreview(chart, "html:"+page, dest+"2") == nil {
		t.Fatal("榜外编号")
	}
}

func TestMasterChart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "javlibrary_best_rated.json")
	raw := `{"updated":1750000000,"items":[{"vid":"a1","url":"https://www.javlibrary.com/cn/?v=a1","image":"https://example.invalid/pic","code":"TEST-333","title":"测试"},{"vid":"b2","url":"https://www.javlibrary.com/cn/b2.html","code":"TEST-123","title":"第二部"}]}`
	if os.WriteFile(file, []byte(raw), 0600) != nil {
		t.Fatal("缓存")
	}
	data, e := javMasterFeed(file, time.Unix(1750000123, 0))
	var items []feedCandidate
	if e != nil || json.Unmarshal(data, &items) != nil || len(items) != 2 || items[0].Code != "TEST-333" || len(items[0].Ratings) != 0 || strings.Contains(string(data), "http") {
		t.Fatal("高评榜顺序或字段错误")
	}
	if _, e = javMasterFeed(file, time.Unix(1750100000, 0)); e == nil {
		t.Fatal("过期榜单")
	}
}

func TestBusEchoCannotEstablishIdentity(t *testing.T) {
	data, e := listingJSON([]byte(listingCardFixture))
	if e != nil {
		t.Fatal(e)
	}
	for _, title := range []string{"", "TEST-124", "TEST-123 TEST-124", "TEST-1234"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/movies/TEST-123" {
				t.Error("错误作品不得查询版本")
			}
			fmt.Fprintf(w, `{"id":"TEST-123","title":%q,"gid":"42","uc":"0"}`, title)
		}))
		if queryChart(data, server.URL, filepath.Join(t.TempDir(), "draft"), false, nil) == nil {
			t.Fatal("误认作品")
		}
		server.Close()
	}
}

func TestBusPackageHints(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows := []busRow{{Title: "TEST-123 1080p", Link: "magnet:?xt=urn:btih:" + strings.Repeat("cd", 20), Size: "3.2GB", IsHD: true, HasSubtitle: true}}
	if e = busHints(db, "TEST-123", rows); e != nil {
		t.Fatal(e)
	}
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	m, e := readHints(tx)
	if e != nil || len(m["TEST-123"]) != 1 {
		t.Fatal("线索缺失", e)
	}
	h := m["TEST-123"][0]
	if h.Height != 1080 || h.Bytes != 0 || h.Subtitles || h.Approx != "3.2GB" {
		t.Fatal("把索引标签当成交付依据")
	}
}

func TestJavBuiltinConfig(t *testing.T) {
	if !strings.Contains(javDefaults, "config_version: 3") || !strings.Contains(javDefaults, "javbus:\n    enabled: true") {
		t.Fatal("刮削配置不完整")
	}
	for _, s := range []string{"http://example.invalid:80", "http://user:secret@localhost:1234", "http://127.0.0.1:80/path", ""} {
		if javConfigFor(s) != javDefaults {
			t.Fatal("意外传递代理配置")
		}
	}
	if !strings.Contains(javConfigFor("http://127.0.0.1:1234"), "default_profile: main") {
		t.Fatal("本机配置")
	}
}
