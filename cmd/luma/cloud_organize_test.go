package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
)

func TestCloudOrganizeBatch(t *testing.T) {
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if initQueue(db) != nil {
		t.Fatal("queue")
	}
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	var mu sync.Mutex
	files := map[string]map[string]int64{"/library": {}}
	moves, removed, refreshes := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auth := r.Header.Get("Authorization")
		if r.Method == "GET" {
			if auth != "" || r.URL.Path != "/p/library/DEMO-001.mp4" || r.Header.Get("Range") != "bytes=0-0" {
				t.Error("试读越界")
			}
			w.Header().Set("Content-Range", "bytes 0-0/100")
			w.WriteHeader(206)
			w.Write([]byte{1})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/info") {
			if auth != "submit" {
				t.Error("查询身份")
			}
			fmt.Fprintf(w, `{"code":200,"data":{"id":%q,"state":2,"progress":99}}`, r.URL.Query().Get("tid"))
			return
		}
		var q struct {
			Path, Name, Dir string
			Src             string `json:"src_dir"`
			Dst             string `json:"dst_dir"`
			Names           []string
			Overwrite       bool
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Overwrite {
			t.Error("无效请求")
			w.WriteHeader(400)
			return
		}
		if auth == "submit" && r.URL.Path == "/api/fs/list" {
			q.Path = strings.Replace(q.Path, "/incoming", "/stage", 1)
		} else if auth == "library" && q.Path == "/library" && r.URL.Path == "/api/fs/list" {
		} else if auth == "clean" {
			q.Path = "/stage" + q.Path
			q.Dir = "/stage" + q.Dir
		} else if auth != "organize" {
			t.Error("整理身份")
		}
		switch path.Base(r.URL.Path) {
		case "list":
			rows := []map[string]any{}
			for n, s := range files[q.Path] {
				rows = append(rows, map[string]any{"name": n, "size": s, "is_dir": false})
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"total": len(rows), "content": rows}})
			return
		case "get":
			n := path.Base(q.Path)
			fmt.Fprintf(w, `{"code":200,"data":{"name":%q,"size":%d,"is_dir":false,"raw_url":"https://example.invalid/file"}}`, n, files[path.Dir(q.Path)][n])
			return
		case "rename":
			dir, n := path.Split(q.Path)
			f := files[path.Clean(dir)]
			f[q.Name] = f[n]
			delete(f, n)
		case "move":
			moves++
			if q.Src == "/stage/box3" {
				w.WriteHeader(502)
				return
			}
			n := q.Names[0]
			files[q.Dst][n] = files[q.Src][n]
			delete(files[q.Src], n)
		case "remove":
			if auth != "clean" || q.Dir != "/stage/box1" || len(q.Names) != 1 || q.Names[0] != "promo.txt" || len(files["/library"]) != 2 {
				t.Error("清理越界")
			}
			removed++
			delete(files[q.Dir], q.Names[0])
		default:
			t.Error("意外调用")
		}
		fmt.Fprint(w, `{"code":200}`)
	}))
	defer srv.Close()
	x := &receiver{cloud: &previewSource{base: srv.URL, dir: "/incoming", token: "read"}, writeToken: "submit"}
	for i := 1; i <= 3; i++ {
		code := fmt.Sprintf("DEMO-%03d", i)
		folder := fmt.Sprintf("box%d", i)
		name := code + "-HD.mp4"
		files["/stage/"+folder] = map[string]int64{name: 100, code + "-HD.zh.srt": 3, "promo.txt": 1}
		_, e = db.Exec("INSERT INTO candidates VALUES(?,?,?,1080,0,0,0,0,'approved')", i, code, code)
		if e != nil {
			t.Fatal(e)
		}
		_, e = db.Exec("INSERT INTO dispatch_outbox VALUES(?,?,?,?,'unknown',1)", i, code, code+".mp4", "openlist115:"+code)
		if e != nil {
			t.Fatal(e)
		}
		if !acceptCheckedDelivery(db, int64(i), x.cloud.scope(), "task-"+folder, name, 104, "", folder, 100) {
			t.Fatal("回执")
		}
	}
	a := &cloudOrganizer{library: &previewSource{base: srv.URL, dir: "/library", token: "library"}, db: db, metadata: root, stage: "/stage", dest: "/library", receiver: x, ops: cloudOps{srv.URL, "organize"}, cleaner: cloudOps{srv.URL, "clean"}, refresh: func() bool { refreshes++; return true }, scrape: func(_ context.Context, c string) ([]byte, error) {
		return []byte("<movie><id>" + c + "</id><title>测试</title><genre>剧情</genre></movie>"), nil
	}}
	handler := localInsights(a.wrap(http.NotFoundHandler()))
	call := func(method, data string) *httptest.ResponseRecorder {
		const origin = "http://127.0.0.1:18096"
		r := httptest.NewRequest(method, origin+"/api/v1/cloud-organize", strings.NewReader(data))
		r.RemoteAddr = "127.0.0.1:4321"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	var preview struct{ Items []cloudPreview }
	w := call("GET", "")
	if json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Items) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	choices := make([]cloudSelection, 3)
	for _, p := range preview.Items {
		if p.Blocked != "" || len(p.Subtitles) != 1 || len(p.Trash) != 1 {
			t.Fatal(p)
		}
		choices[p.ID-1] = cloudSelection{p.ID, p.Revision}
	}
	raw, _ := json.Marshal(map[string]any{"items": choices, "confirm": true, "cleanup": true})
	mu.Lock()
	files["/stage/box2"]["promo.txt"] = 2
	mu.Unlock()
	w = call("POST", string(raw))
	var result struct{ Results []cloudResult }
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Results) != 3 || !result.Results[0].Imported || result.Results[1].Imported || result.Results[2].Imported || moves != 3 || removed != 1 || refreshes != 1 {
		t.Fatal(w.Code, w.Body.String(), moves, removed, refreshes)
	}
	call("POST", string(raw))
	if moves != 3 || removed != 1 || refreshes != 1 {
		t.Fatal("重复执行")
	}
}
