package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
			fmt.Fprint(w, `{"id":"TEST-123","gid":"42","uc":0}`)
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
