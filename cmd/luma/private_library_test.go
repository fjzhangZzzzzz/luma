package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateLibraryRestore(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "private.db")
	family := filepath.Join(dir, "family.db")
	items := []item{{ID: "one", Name: "fixture.mp4", Source: "Local"}}
	shared, err := openStore(family, nil)
	if err != nil {
		t.Fatal(err)
	}
	shared.Close()
	if other, e := openScopedStore(family, items, true); !errors.Is(e, errPrivateScope) || other != nil {
		t.Fatal("family database accepted")
	}
	db, err := openScopedStore(private, items, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE media SET favorite=1,rating='like',position=12,duration=30"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(indexLibrary(db, nil), errPrivateScope) {
		t.Fatal("family rescan allowed")
	}
	if err = indexScopedLibrary(db, items, true); err != nil {
		t.Fatal(err)
	}
	backupRun(t, "backup", "-db", private, "-out", filepath.Join(dir, "backup"))
	backupRun(t, "restore", "-from", filepath.Join(dir, "backup"), "-out", filepath.Join(dir, "restore"))
	db.Close()
	for _, file := range []string{private, filepath.Join(dir, "restore", snapshotName)} {
		if other, e := openStore(file, nil); !errors.Is(e, errPrivateScope) || other != nil {
			t.Fatal("private database accepted")
		}
		restored, e := openScopedStore(file, items, true)
		if e != nil {
			t.Fatal(e)
		}
		states, e := readStates(restored)
		restored.Close()
		if e != nil || !states["one"].Favorite || states["one"].Rating != "like" || states["one"].T != 12 {
			t.Fatal("private feedback lost", e)
		}
	}
}

func TestPrivateLibraryBoundary(t *testing.T) {
	parent := t.TempDir()
	folder := filepath.Join(parent, privateFolder)
	sub := filepath.Join(folder, "sub")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "fixture.mp4"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(parent, "test.db")
	if !validPrivateRoot(folder, db) || validPrivateRoot(parent, db) || validPrivateRoot(folder, ":memory:") {
		t.Fatal("root validation")
	}
	for _, dir := range []string{folder, sub} {
		if reserved, e := privatePath(dir); e != nil || !reserved {
			t.Fatal("unprotected root")
		}
	}
	root, e := os.OpenRoot(parent)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if rows, err := local(root, true); err != nil || len(rows) != 0 {
		t.Fatal("private media found by family scan")
	}
	h := privateLibraryUI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		addr string
		want int
	}{{"127.0.0.1:9000", 204}, {"192.0.2.2:9000", 403}} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18096/api/v1/library", nil)
		r.RemoteAddr = tc.addr
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want || (w.Header().Get("X-Luma-Private") == "1") != (tc.want == 204) {
			t.Fatal("private UI boundary")
		}
	}
}

func TestPrivateCloudFlatListing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/fs/list" || r.Header.Get("Authorization") != "read-only" {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(`{"code":200,"data":{"total":3,"content":[{"name":"clip.mp4","sign":"private"},{"name":"album","is_dir":true},{"name":"ignore.nfo"}]}}`))
	}))
	defer srv.Close()
	source := previewSource{base: srv.URL, dir: "/personal", token: "read-only"}
	if !source.valid("", "") || source.valid(srv.URL, "/personal/staging") {
		t.Fatal("directory boundary")
	}
	rows, err := source.libraryItems(false)
	if err != nil || len(rows) != 1 || rows[0].Name != "clip.mp4" || rows[0].Source != "OpenList" {
		t.Fatal("expected single flat video")
	}
}

func TestPrivateRecursiveRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path string }
		if json.NewDecoder(r.Body).Decode(&q) != nil || r.Header.Get("Authorization") != "reader" {
			w.WriteHeader(403)
			return
		}
		switch q.Path {
		case "/personal":
			w.Write([]byte(`{"code":200,"data":{"total":2,"content":[{"name":"clip.mp4","sign":"a"},{"name":"album","is_dir":true}]}}`))
		case "/personal/album":
			w.Write([]byte(`{"code":200,"data":{"total":1,"content":[{"name":"clip.mp4","sign":"b"}]}}`))
		case "/failed":
			w.Write([]byte(`{"code":200,"data":{"total":2,"content":[{"name":"clip.mp4","sign":"a"},{"name":"missing","is_dir":true}]}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	source := previewSource{base: srv.URL, dir: "/personal", token: "reader"}
	flat, err := source.libraryItems(false)
	if err != nil || len(flat) != 1 {
		t.Fatal("flat")
	}
	tree, err := source.libraryItems(true)
	if err != nil || len(tree) != 2 || tree[0].ID != flat[0].ID || tree[0].ID == tree[1].ID {
		t.Fatal("identity")
	}
	source.dir = "/failed"
	if partial, err := source.libraryItems(true); err == nil || len(partial) > 0 {
		t.Fatal("partial refresh")
	}
}

func TestPrivateCloudCandidateMatch(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"TEST-123","plot":"known"},{"code":"TEST-456"},{"code":"TEST-789"}]`)) != nil {
		t.Fatal("feed")
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	items := []item{
		{Name: "[test-123] 1080p.mp4", Source: "OpenList"},
		{Name: "TEST-456.mp4", Source: "OpenList"},
		{Name: "TEST-456.mkv", Source: "OpenList"},
		{Name: "TEST-789 TEST-456.mp4", Source: "OpenList"},
		{Name: "TEST-789.mp4", Source: "Local"},
	}
	if matchPrivateCloud(tx, items) != nil || items[0].details.PrivateCode != "TEST-123" || items[0].details.Plot != "known" {
		t.Fatal("expected one unique match")
	}
	for _, x := range items[1:] {
		if x.details.PrivateCode != "" {
			t.Fatal("ambiguous or local match")
		}
	}
}

func TestPrivateCloudRatings(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"TEST-101","ratings":[{"source":"Panel","score":7,"votes":12}]}]`)) != nil {
		t.Fatal("feed")
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	items := []item{
		{Source: "OpenList", Name: "[8.1 9.23] test-101 sample.mp4"},
		{Source: "OpenList", Name: "[10.0] TEST-102.mp4"},
		{Source: "Local", Name: "[8] TEST-101.mp4"},
		{Source: "OpenList", Name: "[8] TEST-103.mp4"},
		{Source: "OpenList", Name: "TEST-103.mkv"},
		{Source: "OpenList", Name: "[8] TEST-104 TEST-105.mp4"},
	}
	if err := matchPrivateCloud(tx, items); err != nil {
		t.Fatal(err)
	}
	check := func(i int, key, want string) {
		t.Helper()
		b, err := json.Marshal(items[i].details)
		var fields map[string]json.RawMessage
		if err != nil || json.Unmarshal(b, &fields) != nil || string(fields[key]) != want {
			t.Errorf("item %d: unexpected %s", i, key)
		}
	}
	check(0, "privateRatings", `[{"source":"Panel","score":7,"votes":12}]`)
	check(0, "privateFilenameRatings", `[{"source":"JAVLibrary","score":8.1},{"source":"JAVBus","score":9.23}]`)
	check(1, "privateFilenameRatings", `[{"source":"JAVLibrary","score":10}]`)
	for i := 1; i < len(items); i++ {
		for _, key := range []string{"privateRatings", "privateCode", "title"} {
			check(i, key, "")
		}
		if i > 1 {
			check(i, "privateFilenameRatings", "")
		}
	}
	var pending int
	if tx.QueryRow("SELECT count(*) FROM candidates WHERE status='pending'").Scan(&pending) != nil || pending != 1 {
		t.Fatal("changed candidate state")
	}
}

func TestPrivateFilenameRatingsSyntax(t *testing.T) {
	for i, prefix := range []string{" [8] ", "[08] ", "[0] ", "[8 0] ", "[8 10.1] ", "[11] ", "[8.] ", "[8 9 7] ", "[8,9] ", "[8]", "[8] note ", "[-1] ", "[8  9] "} {
		if privateFilenameRatings(prefix+"TEST-101.mp4", "TEST-101") != nil {
			t.Errorf("accepted invalid prefix %d", i)
		}
	}
}

func TestArchiveOnlyUniquePending(t *testing.T) {
	db, err := openScopedStore(":memory:", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"TEST-123"},{"code":"TEST-456"},{"code":"TEST-789"}]`)) != nil {
		t.Fatal("候选")
	}
	file := func(name string) item { return item{Name: name, Source: "OpenList"} }
	rows, err := archiveMatches(db, []item{file("TEST-123.mp4")}, []item{file("TEST-123.mkv"), file("TEST-456.mp4"), file("TEST-456.mkv"), file("TEST-789.mp4"), file("TEST-555.mp4"), file("TEST-888 TEST-789.mkv")})
	if err != nil || len(rows) != 2 || rows[1].Name != "TEST-789.mp4" || rows[1].Source != archivePreview {
		t.Fatal("归档范围错误", err)
	}
	if err = privateImportDetails(db, rows, "", "", nil); err != nil || rows[1].details.PrivateCode != "TEST-789" {
		t.Fatal("归档关联失败", err)
	}
}

func TestOrganizedCloudRatings(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if initQueue(db) != nil || importFeed(db, []byte(`[{"code":"TEST-111","plot":"补充简介","ratings":[{"source":"Panel","score":8,"votes":55},{"source":"Other","score":6}]}]`)) != nil {
		t.Fatal("feed")
	}
	_, err = db.Exec(`UPDATE candidates SET status='approved';
 INSERT INTO dispatch_outbox VALUES(1,'source','TEST-111.mp4','openlist115:demo','accepted',1);
 INSERT INTO offline_receipts VALUES(1,'scope','job','media.mp4')`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	check := func(source, name string, want int) {
		t.Helper()
		items := []item{{Source: source, Name: name, details: metadata{Title: "NFO", PrivateRatings: []candidateRating{{Source: "other", Score: 9}}}}}
		if err := matchPrivateCloud(tx, items); err != nil {
			t.Fatal(err)
		}
		m := items[0].details
		if len(m.PrivateRatings) != want || m.Title != "NFO" || m.PrivateRatings[0].Score != 9 {
			t.Fatal(m)
		}
		if want == 2 && (m.Plot != "补充简介" || m.PrivateRatings[1].Votes == nil || *m.PrivateRatings[1].Votes != 55) {
			t.Fatal(m)
		}
	}
	check("OpenList", "TEST-111.mp4", 1)
	if _, err = tx.Exec("INSERT INTO candidate_events(candidate,action,status,at) VALUES(1,'staged-import','approved',2)"); err != nil {
		t.Fatal(err)
	}
	check("OpenList", "TEST-111.mp4", 2)
	check(archivePreview, "TEST-111.mp4", 1)
	check("OpenList", "TEST-111.mkv", 1)
}
