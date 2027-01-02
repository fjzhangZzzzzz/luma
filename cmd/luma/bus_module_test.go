package main

import (
	"strings"
	"testing"
)

func TestBusModuleIsolation(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	raw := `{"list":[{"id":"TEST-123","title":"测试作品"}],"id":"TEST-123","title":"TEST-123 测试作品","rows":[{"title":"TEST-123 1080p","link":"magnet:?xt=urn:btih:` + strings.Repeat("ab", 20) + `","size":"4GB","isHD":true}]}`
	for range 2 {
		if applyBusModule(db, []byte(raw)) != nil {
			t.Fatal("导入失败")
		}
	}
	var n int
	if db.QueryRow("SELECT count(*) FROM candidates WHERE status='pending' AND qualified=0 AND height=0").Scan(&n) != nil || n != 1 {
		t.Fatal("重复或误判")
	}
	if applyBusModule(db, []byte(strings.Replace(raw, "TEST-123 测试作品", "TEST-456 测试作品", 1))) == nil {
		t.Fatal("身份冲突")
	}
	if db.QueryRow("SELECT count(*) FROM temp.index_hints WHERE package_bytes=0").Scan(&n) != nil || n != 1 {
		t.Fatal("版本线索")
	}
}
