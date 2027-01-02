package main

import (
	"strings"
	"testing"
)

func TestPublisherDetailIdentity(t *testing.T) {
	const page = `<h2 class="p-workPage__title">测试作品</h2><p class="p-workPage__text">甲<br>乙</p>
 <div class="p-workPage__table">
 <div class="th">女優</div><a href="https://attackers.net/actress/detail/1">甲</a>
 <div class="th">ジャンル</div><a href="https://attackers.net/works/list/genre/1">剧情</a>
 <div class="th">品番</div><p><span>DVD</span>TEST123</p></div>
 <a href="https://attackers.net/actress/detail/2">其他作品</a>`
	var item feedCandidate
	item.Code = "TEST-123"
	item.Title = "TEST-123 测试作品"
	result, err := publisherFeatures([]byte(page), item, publisherReleases)
	if err != nil || len(result.Actors) != 1 || result.Actors[0] != "甲" || len(result.Genres) != 1 || result.Plot != "甲 乙" {
		t.Fatal("解析或范围异常")
	}
	for _, bad := range []string{page + page, strings.Replace(page, "TEST123", "TEST124", 1), strings.Replace(page, "测试作品", "不同标题", 1), strings.Replace(page, "甲<br>乙", "https://example.invalid", 1)} {
		if _, err := publisherFeatures([]byte(bad), item, publisherReleases); err == nil {
			t.Fatal("不应接受资料")
		}
	}
}

func TestPublisherIdentityBlocksPlan(t *testing.T) {
	db, _ := setupDispatch(t, ":memory:", "")
	var item feedCandidate
	item.Code = "TEST-1"
	item.Title = "榜单标题"
	if _, err := db.Exec("UPDATE candidates SET title=?,status='pending' WHERE code=?", item.Title, item.Code); err != nil {
		t.Fatal(err)
	}
	if err := recordTitleMismatch(db, item, titleMismatch{"另一标题", "Attackers"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE IF EXISTS temp.plan_versions"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := plansForStatus(tx, "pending")
	tx.Rollback()
	if err != nil || len(preview) != 1 || !preview[0].Blocked || preview[0].Reason != titleConflictReason {
		t.Fatal(preview, err)
	}
	if _, err := db.Exec("UPDATE candidates SET status='approved' WHERE code=?", item.Code); err != nil {
		t.Fatal(err)
	}
	p, err := readPlan(db)
	if err != nil || len(p) != 1 || !p[0].Blocked || p[0].SourceID != "" || !strings.Contains(p[0].Reason, "身份待核") {
		t.Fatal(p, err)
	}
}
