package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestCloudOpsRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.Header.Get("Authorization") != "test" {
			t.Error("请求身份错误")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("无效请求")
		}
		var want map[string]any
		switch r.URL.Path {
		case "/api/fs/list":
			want = map[string]any{"path": "/src", "refresh": false, "page": float64(1), "per_page": float64(100)}
			io.WriteString(w, `{"code":200,"data":{"total":1,"content":[{"name":"a","size":42,"is_dir":false}]}}`)
		case "/api/fs/rename":
			want = map[string]any{"path": "/src/a", "name": "b", "overwrite": false}
		case "/api/fs/move":
			want = map[string]any{"src_dir": "/src", "dst_dir": "/dst", "names": []any{"b"}, "overwrite": false}
		case "/api/fs/get":
			want = map[string]any{"path": "/dst/b"}
			fmt.Fprintf(w, `{"code":200,"data":{"name":"b","size":42,"is_dir":false,"raw_url":"http://%s/media"}}`, r.Host)
		case "/api/fs/remove":
			want = map[string]any{"dir": "/src", "names": []any{"sample"}}
		default:
			t.Error("意外访问")
			return
		}
		if !reflect.DeepEqual(want, body) {
			t.Errorf("意外参数 %v", body)
		}
		if r.URL.Path != "/api/fs/get" && r.URL.Path != "/api/fs/list" {
			io.WriteString(w, `{"code":200}`)
		}
	}))
	defer server.Close()
	o := cloudOps{server.URL, "test"}
	ctx := t.Context()
	files, err := o.list(ctx, "/src")
	if err != nil || len(files) != 1 || files[0].Name != "a" || files[0].Size != 42 || files[0].Dir {
		t.Fatal(files, err)
	}
	if o.rename(ctx, "/src", "a", "b") != nil || o.move(ctx, "/src", "/dst", "b") != nil || !o.readable(ctx, "/dst", "b", 42) || o.readable(ctx, "/dst", "b", 43) || o.remove(ctx, "/src", []string{"sample"}) != nil || calls.Load() != 6 {
		t.Fatal("操作或链接核验失败")
	}
}

func TestCloudOpsReject(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Redirect(w, r, "/unexpected", 307)
		case 2:
			io.WriteString(w, `{"code":403}`)
		case 3:
			w.WriteHeader(500)
			io.WriteString(w, `{"code":200}`)
		case 4:
			io.WriteString(w, `{"code":200,"data":{"name":"a","size":42,"is_dir":false,"raw_url":"file:///media"}}`)
		default:
			t.Error("意外请求")
		}
	}))
	defer s.Close()
	o := cloudOps{s.URL, "test"}
	ctx := t.Context()
	if o.rename(ctx, "/src", "a", "../b") == nil || o.move(ctx, "/src", "/dst/%2e%2e", "a") == nil || o.remove(ctx, "/", []string{"a"}) == nil || o.remove(ctx, "/src", []string{"a", "a"}) == nil || calls.Load() != 0 {
		t.Fatal("路径验证失败")
	}
	for range 3 {
		if o.move(ctx, "/src", "/dst", "a") == nil {
			t.Fatal("误认成功")
		}
	}
	if o.readable(ctx, "/dst", "a", 42) || calls.Load() != 4 {
		t.Fatal("链接或重试异常")
	}
}
