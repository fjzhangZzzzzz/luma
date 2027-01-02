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
	result, err := publisherFeatures([]byte(page), item)
	if err != nil || len(result.Actors) != 1 || result.Actors[0] != "甲" || len(result.Genres) != 1 || result.Plot != "甲 乙" {
		t.Fatal("解析或范围异常")
	}
	for _, bad := range []string{page + page, strings.Replace(page, "TEST123", "TEST124", 1), strings.Replace(page, "测试作品", "不同标题", 1), strings.Replace(page, "甲<br>乙", "https://example.invalid", 1)} {
		if _, err := publisherFeatures([]byte(bad), item); err == nil {
			t.Fatal("不应接受资料")
		}
	}
}
