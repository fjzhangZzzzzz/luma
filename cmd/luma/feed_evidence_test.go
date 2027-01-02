package main

import (
	"encoding/json"
	"testing"
)

func TestFeatureEvidence(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initQueue(db); err != nil {
		t.Fatal(err)
	}
	first := []byte(`[{"code":"TEST-123","metadataSource":"本地","plot":"初始","actors":["A"],"ratings":[{"source":"Survey","score":7}]}]`)
	next := []byte(`[{"code":"TEST-123","metadataSource":"站点","plot":"新值","actors":["B"],"genres":["剧情"],"ratings":[{"source":"Survey","score":9,"votes":80}]}]`)
	for _, data := range [][]byte{first, next, next} {
		if err = importFeed(db, data); err != nil {
			t.Fatal(err)
		}
	}
	read := func() storedFeatures {
		var s string
		var f storedFeatures
		if err = db.QueryRow("SELECT features FROM candidate_features").Scan(&s); err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal([]byte(s), &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	f := read()
	if f.Plot != "初始" || f.Actors[0] != "A" || f.Genres[0] != "剧情" || f.Ratings[0].Score != 7 || f.Ratings[0].Votes != nil || len(f.Evidence) != 2 || f.Evidence[1].Source != "站点" || f.Evidence[1].Plot != "新值" {
		t.Fatal("合并或来源错误")
	}
	for _, s := range []string{`[{"code":"TEST-123","metadataSource":"https://invalid.example"}]`, `[{"code":"TEST-123","evidence":[]}]`} {
		if importFeed(db, []byte(s)) == nil {
			t.Fatal("不应接受来源地址或伪造的证据列表")
		}
	}
	if _, err = db.Exec(`UPDATE candidate_features SET features='{"plot":"旧值"}'`); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, next); err != nil {
		t.Fatal(err)
	}
	f = read()
	if len(f.Evidence) != 2 || f.Evidence[0].Source != "" || f.Evidence[0].Plot != "旧值" {
		t.Fatal("未保留未知来源")
	}
	if _, err = db.Exec("UPDATE candidates SET status='archived'"); err != nil {
		t.Fatal(err)
	}
	if err = importFeed(db, first); err != nil {
		t.Fatal(err)
	}
	if len(read().Evidence) != 2 {
		t.Fatal("不应修改已审核资料")
	}
}
