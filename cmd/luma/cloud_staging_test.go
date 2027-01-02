package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCloudStagingPreview(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	const target = "TEST-1.mkv"
	request := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: target}}
	if code := reserveDispatch(db, request, rand.Text()); code != 0 {
		t.Fatal(code)
	}
	var refreshed, replaced, offline atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/api/fs/list":
			var req struct{ Path string }
			if r.Method != "POST" || r.Header.Get("Authorization") != "test-token" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/incoming" {
				t.Error("unexpected listing request")
				w.WriteHeader(400)
				return
			}
			sign := "private-sign-old"
			if refreshed.Load() {
				sign = "private-sign-new+value"
			}
			modified := "2026-01-01T00:00:00Z"
			if replaced.Load() {
				modified = "2026-01-01T00:00:01Z"
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"code":200,"data":{"total":1,"content":[{"name":"TEST-1.mkv","size":6,"modified":%q,"sign":%q,"is_dir":false}]}}`, modified, sign)
		case "/p/incoming/TEST-1.mkv":
			if r.Method != "GET" || r.Header.Get("Authorization") != "" || len(r.URL.Query()) != 1 || r.URL.Query().Get("sign") != "private-sign-new+value" || r.Header.Get("Range") != "bytes=1-3" || replaced.Load() {
				t.Error("unexpected playback request")
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Range", "bytes 1-3/6")
			w.WriteHeader(206)
			w.Write([]byte("bcd"))
		default:
			t.Error("unexpected OpenList route")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	mux := http.NewServeMux()
	registerDispatchHistory(mux, db, false, &previewSource{base: srv.URL, dir: "/incoming", token: "test-token"})
	call := func(path, body string, remote bool) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		const origin = "http://127.0.0.1:18096"
		r := httptest.NewRequest(method, origin+"/api/v1/"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:9000"
		if remote {
			r.RemoteAddr = "192.0.2.1:9000"
		}
		if body != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", "application/json")
		} else if path != "dispatch" {
			r.Header.Set("Range", "bytes=1-3")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	type preview struct {
		MediaID, Decision string
		DecisionVersion   int
		CanDecide         bool
	}
	history := func(remote bool) *preview {
		t.Helper()
		w := call("dispatch", "", remote)
		if strings.Contains(w.Body.String(), "private-sign") || strings.Contains(w.Body.String(), "test-token") || strings.Contains(w.Body.String(), srv.URL) {
			t.Fatal("OpenList credentials or URL exposed in history")
		}
		if remote && w.Code == 403 {
			return nil
		}
		var rows []struct {
			ID                int
			MediaID, Decision string
			CanDecide         bool
			Staged            *preview
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].ID != 1 {
			t.Fatalf("history %d %s", w.Code, w.Body)
		}
		if rows[0].MediaID != "" || rows[0].Decision != "" || rows[0].CanDecide {
			t.Fatal("staged file became a library match")
		}
		return rows[0].Staged
	}
	if !acceptDispatch(db, 1) {
		t.Fatal("accept failed")
	}
	if history(true) != nil {
		t.Fatal("remote staging disclosure")
	}
	p := history(false)
	if p == nil || p.MediaID == "" || !p.CanDecide || p.Decision != "" || p.DecisionVersion != 0 {
		t.Fatalf("unexpected preview %+v", p)
	}
	refreshed.Store(true)
	path := "staging/1/" + p.MediaID
	if w := call(path, "", false); w.Code != 206 || w.Body.String() != "bcd" || w.Header().Get("Content-Range") != "bytes 1-3/6" {
		t.Fatalf("range %d %q", w.Code, w.Body)
	}
	denied := func(path, body string, remote bool) {
		t.Helper()
		if w := call(path, body, remote); w.Code < 400 || w.Code >= 500 {
			t.Fatalf("expected refusal for %s, got %d", path, w.Code)
		}
	}
	const decision = "staging/decision"
	body := func(action string, version int) string {
		return fmt.Sprintf(`{"id":1,"mediaId":%q,"decision":%q,"version":%d,"confirm":true}`, p.MediaID, action, version)
	}
	archive := body("archive", 0)
	offline.Store(true)
	if w := call("dispatch", "", false); w.Code != 200 || w.Header().Get("X-Luma-Staging-Unavailable") != "1" || strings.Contains(w.Body.String(), "staged") {
		t.Fatal("offline queue not isolated")
	}
	if w := call(path, "", false); w.Code != 502 {
		t.Fatal("stale stream", w.Code)
	}
	if w := call(decision, archive, false); w.Code != 502 {
		t.Fatal("stale decision", w.Code)
	}
	offline.Store(false)
	denied(path, "", true)
	denied(decision, archive, true)
	denied("staging/2/"+p.MediaID, "", false)
	if w := call(decision, archive, false); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if q := history(false); q == nil || q.Decision != "archive" || q.DecisionVersion != 1 {
		t.Fatalf("decision %+v", q)
	}
	if w := call(decision, body("keep", 0), false); w.Code != 409 {
		t.Fatal(w.Code)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM media").Scan(&count); err != nil || count != 0 {
		t.Fatal("library modified", count, err)
	}
	replaced.Store(true)
	denied(path, "", false)
	denied(decision, body("keep", 1), false)
	if q := history(false); q == nil || q.MediaID == p.MediaID || q.Decision != "" || q.DecisionVersion != 0 {
		t.Fatalf("replacement %+v", q)
	}
}

func TestCloudStagingConfig(t *testing.T) {
	good := previewSource{base: "https://media.example", dir: "/incoming", token: "test-token"}
	if !good.valid(good.base, "/library") {
		t.Fatal("disjoint folders rejected")
	}
	for _, dir := range []string{"", "/", "/incoming", "/INCOMING/files", "/incoming/"} {
		if good.valid(good.base, dir) {
			t.Fatal("overlap accepted", dir)
		}
	}
	for _, dir := range []string{"", "/", "incoming", "/a/../b", "/a%2fb", "/a?b", "//incoming", "/incoming/"} {
		bad := good
		bad.dir = dir
		if bad.valid("", "") {
			t.Fatal("unsafe root accepted", dir)
		}
	}
	for _, base := range []string{"http://media.example", "https://user@media.example", "https://media.example/", "https://media.example?x", "https://media.example/#x"} {
		bad := good
		bad.base = base
		if bad.valid("", "") {
			t.Fatal("unsafe origin accepted", base)
		}
	}
	good.token = ""
	if good.valid("", "") {
		t.Fatal("missing staging credential accepted")
	}
}

func TestCloudReceiptNestedDelivery(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	var extra atomic.Bool
	var childReads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if r.URL.Path != "/api/fs/list" || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("unexpected request")
			return
		}
		switch req.Path {
		case "/incoming":
			fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[{"name":"Original.mkv","is_dir":true},{"name":"Unrelated.mkv","is_dir":true}]}}`)
		case "/incoming/Original.mkv":
			childReads.Add(1)
			suffix := ""
			n := 1
			if extra.Load() {
				suffix = `,{"name":"other.txt"}`
				n++
			}
			fmt.Fprintf(w, `{"code":200,"data":{"total":%d,"content":[{"name":"Original.mkv","size":10,"modified":"2026-01-01T00:00:00Z"}%s]}}`, n, suffix)
		default:
			t.Error("unrelated folder")
		}
	}))
	defer srv.Close()
	s := &previewSource{base: srv.URL, dir: "/incoming", token: "test"}
	check := func(id int64, want int) {
		t.Helper()
		files, e := s.snapshot(t.Context(), db, id)
		if e != nil || len(files) != want {
			t.Fatalf("files %d err %v", len(files), e)
		}
	}
	check(0, 0)
	req := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}}
	if reserveDispatch(db, req, rand.Text()) != 0 || !acceptDelivery(db, 1, s.scope(), "job1", "Original.mkv", 10) {
		t.Fatal("receipt")
	}
	check(2, 0)
	check(0, 1)
	check(1, 1)
	if _, err := db.Exec("UPDATE offline_sizes SET expected=11 WHERE candidate=1"); err != nil {
		t.Fatal(err)
	}
	mismatch := map[string]bool{}
	files, err := s.checkedSnapshot(t.Context(), db, 0, mismatch)
	if err != nil || !mismatch["Original.mkv"] || len(files) != 0 {
		t.Fatal("不能放行大小不符的交付", err)
	}
	check(1, 0)
	if _, err := db.Exec("UPDATE offline_sizes SET expected=10 WHERE candidate=1"); err != nil {
		t.Fatal(err)
	}
	extra.Store(true)
	check(1, 0)
	if childReads.Load() != 5 {
		t.Fatal("unexpected child reads")
	}
}

func TestPackageDelivery(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "db.sqlite"), "")
	if _, e := db.Exec("UPDATE candidates SET status='approved'"); e != nil {
		t.Fatal(e)
	}
	var extra atomic.Value
	extra.Store(`{"name":"poster.jpg","size":2}`)
	var withClip atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Path string }
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("请求格式")
			return
		}
		switch req.Path {
		case "/incoming":
			fmt.Fprint(w, `{"code":200,"data":{"total":3,"content":[{"name":"Bundle","is_dir":true},{"name":"Unknown","is_dir":true},{"name":"Original.mkv","size":10,"modified":"2026-01-01T00:00:00Z"}]}}`)
		case "/incoming/Bundle":
			if withClip.Load() {
				fmt.Fprint(w, `{"code":200,"data":{"total":2,"content":[{"name":"sample.mp4","size":2,"modified":"2026-01-01T00:00:00Z"},{"name":"Original.mkv","size":100,"modified":"2026-01-01T00:00:00Z"}]}}`)
				return
			}
			fmt.Fprintf(w, `{"code":200,"data":{"total":2,"content":[{"name":"Original.mkv","size":10,"modified":"2026-01-01T00:00:00Z"},%s]}}`, extra.Load())
		default:
			t.Error("越界访问")
		}
	}))
	defer srv.Close()
	s := &previewSource{base: srv.URL, dir: "/incoming", token: "readonly"}
	file := filepath.Join(t.TempDir(), "plan.json")
	raw := `[{"sourceId":"opaque_1","infoHash":"` + strings.Repeat("ab", 20) + `","target":"TEST-1.mkv","deliveredName":"Original.mkv","deliveredFolder":"Bundle","bytes":12,"videoBytes":10}]`
	for _, bad := range []string{strings.Replace(raw, "Bundle", "../else", 1), strings.Replace(raw, "Bundle", "bad%2fname", 1), strings.Replace(raw, "10}", "13}", 1), strings.Replace(raw, `,"videoBytes":10`, "", 1), raw} {
		if e := os.WriteFile(file, []byte(bad), 0600); e != nil {
			t.Fatal(e)
		}
		x, e := loadReceiver(file, &receiver{cloud: s}, 1)
		if bad != raw {
			if e == nil {
				t.Fatal("未拒绝目录或容量冲突")
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		v := x.files["opaque_1"]
		req := dispatchRequest{ID: 1, Confirm: true, dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}}
		if reserveDispatch(db, req, rand.Text()) != 0 || !acceptCheckedDelivery(db, 1, s.scope(), "job1", v.filename, v.Bytes, "", v.folder, v.videoBytes) {
			t.Fatal("回执")
		}
	}
	files, e := s.snapshot(t.Context(), db, 1)
	if e != nil || len(files) != 1 || files["Original.mkv"].ID == "" {
		t.Fatal("未找到唯一正片", e)
	}
	for _, bad := range []string{`{"name":"poster.jpg","size":3}`, `{"name":"trailer.mp4","size":2}`, `{"name":"nested","size":2,"is_dir":true}`, `{"name":"other.exe","size":2}`} {
		extra.Store(bad)
		mismatch := map[string]bool{}
		files, e = s.checkedSnapshot(t.Context(), db, 1, mismatch)
		if e != nil || len(files) != 0 || !mismatch["Original.mkv"] {
			t.Fatal("拒绝异常包且不能退回根目录副本", e)
		}
	}
	withClip.Store(true)
	if _, e = db.Exec("UPDATE offline_sizes SET expected=102 WHERE candidate=1; UPDATE offline_packages SET video_bytes=100 WHERE candidate=1"); e != nil {
		t.Fatal(e)
	}
	files, e = s.snapshot(t.Context(), db, 1)
	if e != nil || len(files) != 1 || files["Original.mkv"].ID == "" {
		t.Fatal("小样片不能覆盖正片或进入交付清单", e)
	}
}
