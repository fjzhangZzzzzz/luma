package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStagingImport(t *testing.T) {
	for _, scenario := range []string{"success", "digest match", "digest mismatch", "refresh failed", "collision", "source replaced", "old media", "audit failure"} {
		t.Run(scenario, func(t *testing.T) {
			db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
			if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
				t.Fatal(err)
			}
			const target = "TEST-1.mkv"
			req := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: target}}
			receipt := rand.Text()
			if strings.HasPrefix(scenario, "digest") {
				expected := "abcdef"
				if scenario == "digest mismatch" {
					expected = "abcdeg"
				}
				receipt = (delivery{dispatchPayload: req.dispatchPayload, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(expected)))}).receipt()
			}
			if reserveDispatch(db, req, receipt) != 0 || !acceptDispatch(db, 1) {
				t.Fatal("dispatch failed")
			}
			root := func() *os.Root {
				r, err := os.OpenRoot(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { r.Close() })
				return r
			}
			stage, library := root(), root()
			write := func(r *os.Root, s string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(r.Name(), target), []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(r *os.Root, s string) {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(r.Name(), target))
				if err != nil || string(b) != s {
					t.Fatalf("want %q, got %q (%v)", s, b, err)
				}
			}
			write(stage, "abcdef")
			id, ok := stagingID(stage, target)
			if !ok {
				t.Fatal("missing staged file")
			}
			mux := http.NewServeMux()
			registerDispatchHistory(mux, db, false, &previewSource{root: stage})
			calls := 0
			refresh := func() bool {
				calls++
				check(library, "abcdef")
				return scenario != "refresh failed"
			}
			normal := stagingImport(mux, db, &previewSource{root: stage}, library, 6, refresh)
			post := func(handler http.Handler, route, body string, remote bool, want int) {
				t.Helper()
				const origin = "http://127.0.0.1:18096"
				r := httptest.NewRequest("POST", origin+"/api/v1/staging/"+route, strings.NewReader(body))
				r.RemoteAddr = "127.0.0.1:9000"
				if remote {
					r.RemoteAddr = "192.0.2.1:9000"
				}
				r.Header.Set("Origin", origin)
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s %s: got %d %s, want %d", route, body, w.Code, w.Body, want)
				}
			}
			decide := func(action string, v int) {
				t.Helper()
				post(normal, "decision", fmt.Sprintf(`{"id":1,"mediaId":%q,"version":%d,"decision":%q,"confirm":true}`, id, v, action), false, 204)
			}
			body := func(v int, name string, confirm bool) string {
				return fmt.Sprintf(`{"id":1,"mediaId":%q,"version":%d,"target":%q,"confirm":%t}`, id, v, name, confirm)
			}
			decide("archive", 0)
			post(normal, "import", body(1, target, true), false, 409)
			decide("keep", 1)
			valid := body(2, target, true)
			post(normal, "import", valid, true, 403)
			post(normal, "import", body(2, target, false), false, 400)
			post(normal, "import", body(2, "../escape.mkv", true), false, 400)
			post(normal, "import", body(1, target, true), false, 409)
			limited := stagingImport(mux, db, &previewSource{root: stage}, library, 5, refresh)
			post(limited, "import", valid, false, 413)
			empty := func() {
				t.Helper()
				if entries, err := os.ReadDir(library.Name()); err != nil || len(entries) != 0 {
					t.Fatalf("unexpected library entries %v (%v)", entries, err)
				}
			}
			empty()
			wantCalls := 0
			switch scenario {
			case "digest mismatch":
				post(normal, "import", valid, false, 422)
				empty()
				check(stage, "abcdef")
				var n int
				if err := db.QueryRow("SELECT COUNT(*) FROM import_evidence").Scan(&n); err != nil || n != 0 {
					t.Fatal("摘要不符仍生成入库依据")
				}
			case "old media":
				if _, err := db.Exec("INSERT INTO media(id,name,source) VALUES(?,?,?)", identify("Local", library.Name(), target), target, "Local"); err != nil {
					t.Fatal(err)
				}
				post(normal, "import", valid, false, 409)
				empty()
			case "audit failure":
				if _, err := db.Exec(`CREATE TRIGGER reject_import BEFORE INSERT ON candidate_events WHEN NEW.action='staged-import' BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
					t.Fatal(err)
				}
				post(normal, "import", valid, false, 500)
				empty()
			case "collision":
				write(library, "original")
				post(normal, "import", valid, false, 409)
				check(library, "original")
				check(stage, "abcdef")
			case "source replaced":
				write(stage, "replacement")
				post(normal, "import", valid, false, 409)
				empty()
			default:
				wantCalls = 1
				code := 204
				if scenario == "refresh failed" {
					code = 202
				}
				post(normal, "import", valid, false, code)
				check(stage, "abcdef")
				check(library, "abcdef")
				post(normal, "import", valid, false, 409)
				var n int
				if err := db.QueryRow("SELECT COUNT(*) FROM candidate_events WHERE action='staged-import'").Scan(&n); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				if scenario == "success" {
					write(stage, "changed")
					items, err := local(library, false)
					if err != nil || len(items) != 1 {
						t.Fatal(err)
					}
					if err = indexLibrary(db, items); err != nil {
						t.Fatal(err)
					}
					if _, err = db.Exec(`INSERT INTO candidate_features VALUES(1,'{"actors":["Sample"],"genres":["Space"],"plot":"orbital rescue"}')`); err != nil {
						t.Fatal(err)
					}
					if err = importFeed(db, []byte(`[{"code":"TEST-2","title":"Next","height":1080,"actors":["Sample"],"genres":["Space"],"plot":"orbital rescue"}]`)); err != nil {
						t.Fatal(err)
					}
					rank := func(private bool, rating, reason string, want int) {
						t.Helper()
						if _, err = db.Exec("UPDATE media SET rating=?,reason=? WHERE id=?", rating, reason, items[0].ID); err != nil {
							t.Fatal(err)
						}
						rows, e := rankedShortlist(db, items, nil, private)
						if e != nil || len(rows) != 1 || want == 0 && rows[0].Score != 0 || want != 0 && rows[0].Score*float64(want) <= 0 {
							t.Fatalf("%s %s: %+v %v", rating, reason, rows, e)
						}
					}
					for _, reason := range []string{"cast", "theme", "story"} {
						rank(true, "like", reason, 1)
						rank(true, "dislike", reason, -1)
						rank(false, "like", reason, 0)
					}
					rank(true, "dislike", "quality", 0)
					rank(true, "", "", 0)
					if len(items[0].details.Actors) != 0 {
						t.Fatal("review features leaked")
					}
					items[0].details.Actors = []string{"Other"}
					rank(true, "like", "cast", 0)
					items[0].details.Actors = nil
					write(library, "replacement")
					rank(true, "like", "cast", 0)
					write(library, "abcdef")
					check(library, "abcdef")
				}
				if err := library.Remove(target); err != nil {
					t.Fatal(err)
				}
				post(normal, "import", valid, false, 409)
				empty()
			}
			if calls != wantCalls {
				t.Fatalf("refresh called %d times, want %d", calls, wantCalls)
			}
			var action string
			var version int
			err := db.QueryRow("SELECT decision,version FROM preview_decisions WHERE candidate=1 AND media_id=?", id).Scan(&action, &version)
			if err != nil || action != "keep" || version != 2 {
				t.Fatalf("decision %q v%d (%v)", action, version, err)
			}
		})
	}
}

func TestCloudStagedCopy(t *testing.T) {
	for _, scenario := range []string{"changed", "truncated", "ok"} {
		t.Run(scenario, func(t *testing.T) {
			db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
			if _, err := db.Exec("UPDATE candidates SET status='approved', code='TEST-123'; UPDATE plan_versions SET code='TEST-123'"); err != nil {
				t.Fatal(err)
			}
			var copied atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/fs/list":
					if r.Header.Get("Authorization") != "test" {
						t.Error("missing list identity")
					}
					second := 0
					if copied.Load() && scenario == "changed" {
						second = 1
					}
					fmt.Fprintf(w, `{"code":200,"data":{"total":1,"content":[{"name":"Original.mkv","size":6,"modified":"2026-01-01T00:00:0%dZ","sign":"short"}]}}`, second)
				case "/p/incoming/Original.mkv":
					if r.Header.Get("Authorization") != "" || r.URL.Query().Get("sign") != "short" {
						t.Error("invalid stream identity")
					}
					copied.Store(true)
					if scenario == "truncated" {
						fmt.Fprint(w, "abc")
						return
					}
					fmt.Fprint(w, "abcdef")
				default:
					t.Error("unexpected route")
				}
			}))
			defer srv.Close()
			s := &previewSource{base: srv.URL, dir: "/incoming", token: "test"}
			req := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-123.mkv"}}
			receipt := rand.Text()
			if strings.HasPrefix(scenario, "digest") {
				expected := "abcdef"
				if scenario == "digest mismatch" {
					expected = "abcdeg"
				}
				receipt = (delivery{dispatchPayload: req.dispatchPayload, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(expected)))}).receipt()
			}
			if reserveDispatch(db, req, receipt) != 0 || !acceptWithReceipt(db, 1, s.scope(), "job", "Original.mkv") {
				t.Fatal("receipt")
			}
			files, e := s.snapshot(t.Context(), db, 1)
			if e != nil {
				t.Fatal(e)
			}
			id := files["Original.mkv"].ID
			if _, e = db.Exec("INSERT INTO preview_decisions VALUES(1,?,'keep',1)", id); e != nil {
				t.Fatal(e)
			}
			library, e := os.OpenRoot(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer library.Close()
			v := stagedCopy{1, 1, id, "TEST-123.mkv"}
			s.completed = func(context.Context, *sql.DB, int64) bool { return false }
			if status := v.publish(t.Context(), db, s, library, 6); status != 412 || copied.Load() {
				t.Fatal("未完成任务不允许读取正片", status)
			}
			s.completed = func(_ context.Context, _ *sql.DB, candidate int64) bool { return candidate == 1 }
			if v.publish(t.Context(), db, s, library, 5) != 413 || copied.Load() {
				t.Fatal("quota")
			}
			if scenario == "ok" {
				s.scraper = &javScraper{filepath.Join(library.Name(), "missing-javinizer"), ""}
				if status := v.publish(t.Context(), db, s, library, 6); status != 424 || copied.Load() {
					t.Fatal("刮削失败前不应读取视频", status)
				}
				s.scraper = nil
			}
			code := v.publish(t.Context(), db, s, library, 6)
			if code != map[string]int{"ok": 204, "changed": 409, "truncated": 502}[scenario] {
				t.Fatal(code)
			}
			if scenario == "ok" {
				b, e := os.ReadFile(filepath.Join(library.Name(), v.target))
				if e != nil || string(b) != "abcdef" {
					t.Fatal("copy")
				}
				if v.publish(t.Context(), db, s, library, 6) != 409 {
					t.Fatal("replay")
				}
			} else if entries, e := os.ReadDir(library.Name()); e != nil || len(entries) > 0 {
				t.Fatal("partial output")
			}
		})
	}
}
