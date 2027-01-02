package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenListOfflineDispatch(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	const writeToken = "synthetic-writer"
	for _, tc := range []struct {
		name   string
		status int
		writes int32
	}{
		{"accepted", 204, 1},
		{"duplicate-task", 204, 1},
		{"poll-failed", 204, 1}, {"not-visible", 204, 1}, {"other-id", 204, 1},
		{"package", 204, 1},
		{"https", 204, 1},
		{"business-error", 502, 1},
		{"redirect", 502, 1},
		{"missing-task", 502, 1},
		{"existing", 409, 0},
		{"stale", 409, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := "magnet:?xt=urn:btih:" + hash
			manifest := `[{"sourceId":"opaque_1","target":"TEST-1.mkv","bytes":4294967296,"infoHash":"` + hash + `"}]`
			if tc.name == "package" {
				manifest = strings.Replace(manifest, `"bytes":`, `"deliveredFolder":"bundle","deliveredName":"film.mkv","videoBytes":4000000000,"bytes":`, 1)
			}
			if tc.name == "https" {
				link = "https://media.example/TEST-1.mkv"
				manifest = strings.Replace(manifest, `"bytes":`, `"sha256":"`+strings.Repeat("b", 64)+`","bytes":`, 1)
				manifest = strings.Replace(strings.Replace(manifest, "infoHash", "httpsURL", 1), hash, link, 1)
			}
			var lists, writes, refreshes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || (r.URL.RawQuery != "" && r.URL.Path != "/api/task/offline_download/info") || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" {
					t.Error("unexpected provider request")
				}
				if r.URL.Path == "/api/task/offline_download/info" {
					if r.Method != "POST" || r.URL.RawQuery != "tid=task-1" || r.Header.Get("Authorization") != writeToken {
						t.Error("unsafe status request")
					}
					if message := map[string]string{"poll-failed": "failed to get status of task-1, retried 6 times", "not-visible": "failed to download task-1, error: the task has been deleted", "other-id": "failed to get status of private, retried 6 times"}[tc.name]; message != "" {
						fmt.Fprintf(w, `{"code":200,"data":{"id":"task-1","state":7,"progress":3.5,"error":%q}}`, message)
						return
					}
					if tc.name == "duplicate-task" {
						fmt.Fprint(w, `{"code":200,"data":{"id":"task-1","state":7,"progress":0,"error":"private 10008 任务已存在，请勿输入重复的链接地址"}}`)
						return
					}
					fmt.Fprint(w, `{"code":200,"data":{"id":"task-1","state":1,"progress":37.2,"name":"private","error":"private"}}`)
					return
				}
				var body struct {
					NoAutoRetry  bool `json:"no_auto_retry"`
					Refresh      bool
					Path, Tool   string
					URLs         []string
					DeletePolicy string `json:"delete_policy"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || (body.Path != "/incoming" && !(tc.name == "package" && body.Refresh && body.Path == "/incoming/bundle")) {
					t.Error("invalid provider payload")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/fs/list":
					if body.Refresh {
						if r.Header.Get("Authorization") != writeToken || len(body.URLs) != 0 {
							t.Error("刷新身份或参数不符")
						}
						refreshes.Add(1)
						if writes.Load() == 0 {
							if tc.name == "existing" || tc.name == "stale" {
								fmt.Fprint(w, `{"code":200,"data":{"total":1,"content":[{"name":"TEST-1.mkv"}]}}`)
							} else {
								fmt.Fprint(w, `{"code":200,"data":{"total":0,"content":[]}}`)
							}
							return
						}
						if tc.name == "package" && body.Path == "/incoming" {
							fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[{"name":"other","is_dir":true},{"name":"bundle","is_dir":true}]}}`)
							return
						}
						fmt.Fprint(w, `{"code":200,"data":{"total":0,"content":[]}}`)
						return
					}
					lists.Add(1)
					if writes.Load() != 0 || r.Header.Get("Authorization") != "read-only" || len(body.URLs) != 0 {
						t.Error("unexpected listing request")
					}
					if tc.name == "existing" {
						fmt.Fprint(w, `{"code":200,"data":{"total":1,"content":[{"name":"TEST-1.mkv"}]}}`)
						return
					}
					fmt.Fprint(w, `{"code":200,"data":{"total":0,"content":[]}}`)
				case "/api/fs/add_offline_download":
					writes.Add(1)
					if !body.NoAutoRetry || lists.Load() != 1 || r.Header.Get("Authorization") != writeToken || len(body.URLs) != 1 || body.URLs[0] != link || body.Tool != "115 Open" || body.DeletePolicy != "delete_never" {
						t.Error("unexpected offline submission")
					}
					switch tc.name {
					case "business-error":
						fmt.Fprintf(w, `{"code":500,"message":"%s %s task-1","data":{"tasks":[{"id":"task-1"}]}}`, hash, writeToken)
					case "redirect":
						http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
					case "missing-task":
						fmt.Fprint(w, `{"code":200,"data":{"tasks":[]}}`)
					default:
						fmt.Fprint(w, `{"code":200,"data":{"tasks":[{"id":"task-1"}]}}`)
					}
				default:
					t.Error("unexpected provider endpoint")
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			dir := t.TempDir()
			db, mux := setupDispatch(t, filepath.Join(dir, "db.sqlite"), "")
			cfg := filepath.Join(dir, "offline.json")
			if err := os.WriteFile(cfg, []byte(manifest), 0600); err != nil {
				t.Fatal(err)
			}
			x, err := newOfflineReceiver(cfg, &previewSource{base: srv.URL, dir: "/incoming", token: "read-only"}, writeToken, 1024)
			if err != nil {
				t.Fatal(err)
			}
			handler := x.wrap(mux, db)
			digest := x.files["opaque_1"].SHA
			post := func(confirm string, want int) {
				t.Helper()
				const origin = "http://127.0.0.1:18096"
				r := httptest.NewRequest("POST", origin+"/api/v1/dispatch", strings.NewReader(dispatchTestBody))
				r.RemoteAddr = "127.0.0.1:9000"
				r.Header.Set("Origin", origin)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer synthetic-private")
				r.Header.Set("Cookie", "session=synthetic-private")
				r.Header.Set("X-Luma-Expected-SHA256", confirm)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				reply := fmt.Sprint(w.Header()) + w.Body.String()
				for _, secret := range []string{link, hash, digest, writeToken, "read-only", "task-1", srv.URL, "magnet:", "synthetic-private"} {
					if strings.Contains(reply, secret) {
						t.Fatal("sensitive dispatch response")
					}
				}
				if w.Code != want {
					t.Fatalf("dispatch status %d, want %d", w.Code, want)
				}
			}
			post(digest, 409)
			if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
				t.Fatal(err)
			}
			post(strings.Repeat("0", 64), 409)
			if refreshes.Load() != 0 || lists.Load() != 0 || writes.Load() != 0 {
				t.Fatal("provider contacted before confirmation")
			}
			post(digest, tc.status)
			if tc.status == 204 {
				if tc.name == "https" {
					var frozen string
					if err := db.QueryRow("SELECT sha256 FROM offline_digests WHERE candidate=1").Scan(&frozen); err != nil || frozen != strings.Repeat("b", 64) {
						t.Fatal("回执未冻结文件摘要")
					}
				}
				var expected int64
				if err := db.QueryRow("SELECT expected FROM offline_sizes WHERE candidate=1").Scan(&expected); err != nil || expected != 4294967296 {
					t.Fatal("大小未随回执冻结", err)
				}
				wantRefresh := int32(2)
				if tc.name == "package" {
					wantRefresh = 3
				}
				for _, id := range []string{"1", "2"} {
					refresh := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/receiver/refresh", strings.NewReader(id))
					refresh.RemoteAddr = "127.0.0.1:9000"
					refresh.Header.Set("Origin", "http://127.0.0.1:18096")
					refresh.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, refresh)
					if rec.Code != map[string]int{"1": 204, "2": 404}[id] || refreshes.Load() != wantRefresh || rec.Body.Len() != 0 {
						t.Fatal("刷新范围", rec.Code, refreshes.Load())
					}
					req := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/receiver/status?id="+id, nil)
					req.RemoteAddr = "127.0.0.1:9000"
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, req)
					expectedState := `{"progress":37.2,"state":"running"}`
					if tc.name == "duplicate-task" {
						expectedState = `{"progress":0,"reason":"duplicate","state":"failed"}`
					}
					if tc.name == "poll-failed" || tc.name == "not-visible" {
						expectedState = `{"progress":3.5,"reason":"status_unavailable","state":"failed"}`
					}
					if tc.name == "other-id" {
						expectedState = `{"progress":3.5,"state":"failed"}`
					}
					if id == "1" && (w.Code != 200 || strings.TrimSpace(w.Body.String()) != expectedState) {
						t.Fatal("unexpected task status", w.Code)
					}
					if id == "2" && w.Code != 404 {
						t.Fatal("other task exposed")
					}
				}
			}
			post(digest, 409)
			wantLists := int32(1)
			// 预检发现冲突时不占用名额。再次确认时会重新检查目录。
			if tc.name == "existing" || tc.name == "stale" {
				wantLists = 2
			}
			if lists.Load() != wantLists || writes.Load() != tc.writes {
				t.Fatalf("lists=%d submissions=%d", lists.Load(), writes.Load())
			}
		})
	}
}

func TestOfflineLimits(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sources.json")
	s := &previewSource{base: "https://media.example", dir: "/incoming", token: "read"}
	row := `{"sourceId":"one","target":"TEST-1.mp4","infoHash":"0123456789abcdef0123456789abcdef01234567"}`
	second := strings.ReplaceAll(strings.ReplaceAll(row, "one", "two"), "01234567", "abcdefab")
	for _, bad := range []string{row + "," + second, strings.Replace(row, "01234567", "magnet:?", 1), strings.Replace(row, "TEST-1", "../TEST-1", 1), strings.Replace(row, "infoHash", "url", 1)} {
		if err := os.WriteFile(file, []byte("["+bad+"]"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := newOfflineReceiver(file, s, "write", 1); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if err := os.WriteFile(file, []byte("["+row+"]"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "read", "  "} {
		if _, err := newOfflineReceiver(file, s, key, 1); err == nil {
			t.Fatal("invalid credential accepted")
		}
	}
}

func TestMagnetManifestPreview(t *testing.T) {
	hash := strings.Repeat("ab", 20)
	uri := "magnet:?xt=urn:btih:" + strings.ToUpper(hash) + "&dn=title&tr=https%3A%2F%2Fexample.invalid"
	if magnetHash(uri) != hash {
		t.Fatal("canonical hash")
	}
	for _, bad := range []string{uri + "&xt=urn:btih:" + hash, uri + "&XT=x", uri + "#frag", "magnet:?xt=urn:btih:bad", "https://example.invalid"} {
		if magnetHash(bad) != "" {
			t.Fatal("accepted invalid magnet")
		}
	}
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"DEMO-123"}]`)) != nil {
		t.Fatal("feed")
	}
	file := filepath.Join(t.TempDir(), "offline.json")
	write := func(extra string) {
		if os.WriteFile(file, []byte(fmt.Sprintf(`[{"target":"DEMO-123.mkv","height":1080,"subtitles":true,"magnet":%q%s}]`, uri, extra)), 0600) != nil {
			t.Fatal("write")
		}
	}
	write(`,"infoHash":"` + hash + `"`)
	if previewOfflineInventory(db, file) == nil {
		t.Fatal("ambiguous source")
	}
	for _, invalid := range []string{"0", "-1", "1.5", "9007199254740992", "null"} {
		write(`,"bytes":` + invalid)
		if previewOfflineInventory(db, file) == nil {
			t.Fatal("接受了无效大小")
		}
	}
	write(`,"bytes":4294967296`)
	if previewOfflineInventory(db, file) != nil {
		t.Fatal("带大小的清单")
	}
	var n int64
	if err := db.QueryRow("SELECT bytes FROM temp.plan_sizes").Scan(&n); err != nil || n != 4294967296 {
		t.Fatal(n, err)
	}
	write("")
	if previewOfflineInventory(db, file) != nil {
		t.Fatal("preview")
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	plans, err := plansForStatus(tx, "pending")
	if err != nil || len(plans) != 1 || plans[0].Blocked || plans[0].SourceID != identify("offline-source", "", hash) || !plans[0].Subtitles {
		t.Fatal("invalid preview")
	}
}

func TestOfflineHTTPSManifest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sources.json")
	src := &previewSource{base: "https://storage.example", dir: "/test", token: "read"}
	row := `[{"sourceId":"opaque_1","target":"TEST-1.webm","bytes":44810800,"httpsURL":"https://media.example/film.webm"}]`
	check := func(data string, ok bool) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		x, err := newOfflineReceiver(file, src, "write", 1)
		if (err == nil) != ok {
			t.Fatal("清单判断错误", err)
		}
		if ok && x.files["opaque_1"].filename != "film.webm" {
			t.Fatal("未使用交付文件名")
		}
	}
	check(row, true)
	for _, link := range []string{"http://media.example/film.webm", "https://127.0.0.1/film.webm", "https://media.local/film.webm", "https://user@media.example/film.webm", "https://media.example/film.webm?key=value", "https://media.example/film.mp4", "https://media.example/film.webm#x"} {
		check(strings.Replace(row, "https://media.example/film.webm", link, 1), false)
	}
	check(strings.Replace(row, `"bytes":44810800,`, "", 1), false)
	check(strings.Replace(row, `"bytes":`, `"infoHash":"0123456789abcdef0123456789abcdef01234567","bytes":`, 1), false)
	check(strings.Replace(row, `"bytes":`, `"deliveredName":"wrong.webm","bytes":`, 1), false)
}

func TestOfflineDailyBudget(t *testing.T) {
	file := filepath.Join(t.TempDir(), "quota.sqlite")
	db, _ := setupDispatch(t, file, "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	req := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}}
	b := offlineBudget{2, 100, 1}
	for _, tc := range []struct {
		size   int64
		status int
	}{{0, 422}, {101, 429}, {60, 0}} {
		if got := reserveWithBudget(db, req, "openlist115:test", b, tc.size); got != tc.status {
			t.Fatal(got, tc)
		}
	}
	now := time.Now()
	check := func(limit offlineBudget, size int64, at time.Time, want int) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if got := limit.check(tx, 2, size, at); got != want {
			t.Fatalf("额度判断 %d 预期 %d", got, want)
		}
	}
	check(offlineBudget{2, 100, 2}, 1, now, 429)
	if !acceptDelivery(db, 1, "scope", "job", "file.mkv", 60) {
		t.Fatal("受理")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	db, err = openStore(file, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(b, 40, now, 429)
	check(b, 40, now.AddDate(0, 0, 1), 429)
	if _, err = db.Exec("INSERT INTO preview_decisions VALUES(1,'stage','keep',1)"); err != nil {
		t.Fatal(err)
	}
	check(b, 40, now, 0)
	check(b, 41, now, 429)
	check(offlineBudget{1, 100, 1}, 1, now, 429)
	check(b, 100, now.AddDate(0, 0, 1), 0)
}
