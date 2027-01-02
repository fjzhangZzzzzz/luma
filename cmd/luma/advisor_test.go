package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func advisorPost(h http.Handler, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://127.0.0.1:18096/api/v1/advisor", strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://127.0.0.1:18096")
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func advisorDB(t *testing.T) *sql.DB {
	t.Helper()
	db, e := openStore(":memory:", nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	return db
}

func TestAdvisorDisabledAndRequestBoundary(t *testing.T) {
	db := advisorDB(t)
	m := http.NewServeMux()
	if registerAdvisor(m, db, "", "", "", false, false) != nil || advisorPost(m, `{"confirm":true}`, nil).Code != 404 {
		t.Fatal("enabled by default")
	}
	for _, target := range []string{"https://example.invalid", "http://192.0.2.1", "http://localhost", "http://user@127.0.0.1", "http://127.0.0.1/?key=x"} {
		if registerAdvisor(m, db, target, "mock", "", false, false) == nil {
			t.Fatal("accepted endpoint")
		}
	}
	if e := registerAdvisor(m, db, "https://example.invalid", "mock", "", true, false); e != nil {
		t.Fatal(e)
	}
	for _, body := range []string{`{}`, `{"confirm":false}`, `{"confirm":true,"confirm":false}`, `{"confirm":true,"action":"approve"}`, `{"confirm":true}{}`, `{"confirm":true,"preference":null}`, `{"confirm":true,"preference":"file:///private"}`, `{"confirm":true,"preference":"Bearer private"}`, `{"confirm":true,"preference":"` + strings.Repeat("字", 161) + `"}`} {
		if advisorPost(m, body, nil).Code != 400 {
			t.Fatal("unsafe request accepted")
		}
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.RemoteAddr = "192.0.2.7:3000" },
		func(r *http.Request) { r.Header.Set("Origin", "https://example.invalid") },
		func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		func(r *http.Request) { r.Host = "localhost:18096" },
	} {
		if advisorPost(m, `{"confirm":true}`, modify).Code != 403 {
			t.Error("origin restriction failed")
		}
	}
	if w := advisorPost(m, `{"confirm":true}`, nil); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal("empty queue")
	}
}

func TestAdvisorAnonymousRankingAndCache(t *testing.T) {
	db := advisorDB(t)
	for i := 0; i < 15; i++ {
		title := fmt.Sprintf("CODE-%d Fiction", i)
		if i == 2 {
			title = "excluded-oldest"
		}
		if i == 3 {
			title = "https://invalid.test/unsafe"
		}
		if i == 4 {
			title = "Bearer synthetic-private"
		}
		if i == 5 {
			title = "C:\\private\\somefile"
		}
		status := "pending"
		if i == 0 {
			status = "approved"
		}
		if i == 1 {
			status = "archived"
		}
		if _, e := db.Exec("INSERT INTO candidates(id,code,title,height,classic,qualified,story,subtitles,status) VALUES(?,?,?,1080,0,0,0,0,?)", 9000+i, fmt.Sprintf("CODE-%d", i), title, status); e != nil {
			t.Fatal(e)
		}
	}
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-credential" {
			t.Error("invalid route or auth")
		}
		body, _ := io.ReadAll(r.Body)
		for _, s := range []string{"CODE-", "9014", "private", "unsafe", "fake-credential", "excluded-oldest", "tools", "approved", "archived"} {
			if strings.Contains(string(body), s) {
				t.Errorf("leaked %s", s)
			}
		}
		var in struct {
			Messages []struct{ Content string }
			Budget   int `json:"max_tokens"`
		}
		var data struct {
			Candidates []advisorCandidate
			Preference string
		}
		if json.Unmarshal(body, &in) != nil || len(in.Messages) != 2 || in.Budget != 1200 || json.Unmarshal([]byte(in.Messages[1].Content), &data) != nil || len(data.Candidates) != 12 || data.Preference != "科幻" {
			t.Error("unexpected payload")
			return
		}
		var scores []map[string]any
		for i, x := range data.Candidates {
			if x.Index != i+1 || x.Quality != 1080 {
				t.Error("unexpected candidate")
			}
			scores = append(scores, map[string]any{"index": i + 1, "score": i, "why": "适合"})
		}
		raw, _ := json.Marshal(scores)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": string(raw)}}}})
	}))
	defer svc.Close()
	for i := 0; i < 2; i++ {
		m := http.NewServeMux()
		if e := registerAdvisor(m, db, svc.URL, "mock", "fake-credential", false, false); e != nil {
			t.Fatal(e)
		}
		w := advisorPost(m, `{"confirm":true,"preference":"科幻"}`, nil)
		var result []advisorResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 12 || result[0].ID != 9003 || result[0].Score != 11 || result[11].ID != 9014 {
			t.Fatal("ranking or ID mapping", w.Code)
		}
	}
	var n int
	if e := db.QueryRow("SELECT count(*) FROM candidates WHERE status='pending'").Scan(&n); e != nil || n != 13 || calls.Load() != 1 {
		t.Fatal("queue mutated or cache bypassed")
	}
}

func TestAdvisorBudgetAndFailure(t *testing.T) {
	db := advisorDB(t)
	if _, e := db.Exec("INSERT INTO candidates(code,title,height,classic,qualified,story,subtitles) VALUES('X','A',720,0,0,0,0)"); e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/never", 307)
	}))
	defer svc.Close()
	m := http.NewServeMux()
	if e := registerAdvisor(m, db, svc.URL, "mock", "", false, false); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < advisorHourly; i++ {
		if w := advisorPost(m, `{"confirm":true}`, nil); w.Code != 502 || w.Body.Len() != 0 {
			t.Fatal("failed result exposed")
		}
	}
	if advisorPost(m, `{"confirm":true}`, nil).Code != 429 || calls.Load() != advisorHourly {
		t.Fatal("limit bypassed")
	}
	if _, e := db.Exec("UPDATE advisor_calls SET at=at-3601"); e != nil {
		t.Fatal(e)
	}
	if advisorPost(m, `{"confirm":true}`, nil).Code != 502 || calls.Load() != advisorHourly+1 {
		t.Fatal("budget did not recover")
	}
}

func TestAdvisorRejectsUnsafeOutput(t *testing.T) {
	for _, raw := range []string{`[]`, `[{"index":2,"score":10,"why":"x"}]`, `[{"index":1,"score":101,"why":"x"}]`, `[{"index":1,"score":null,"why":"x"}]`, `[{"index":1,"why":"x"}]`, `[{"index":1,"score":0,"why":"x","action":"approve"}]`, `[{"index":1,"score":0,"why":"https://unsafe"}]`, `[{"index":1,"score":0,"why":"x"},{"index":1,"score":10,"why":"x"}]`} {
		if parseAdvisor(raw, []int64{700}, "") != nil {
			t.Fatal("unsafe result accepted")
		}
	}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"unexpected","tool_calls":[{}]}}]}`)
	}))
	defer svc.Close()
	if askAdvisor(context.Background(), svc.URL, "mock", "", "") != "" {
		t.Fatal("tool call accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if askAdvisor(ctx, svc.URL, "mock", "", "") != "" {
		t.Fatal("deadline ignored")
	}
}

func TestAdvisorBusyDoesNotHoldDatabase(t *testing.T) {
	db := advisorDB(t)
	if _, e := db.Exec("INSERT INTO candidates(code,title,height,classic,qualified,story,subtitles) VALUES('ZZ','Rain',1080,0,0,0,0)"); e != nil {
		t.Fatal(e)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(503)
	}))
	defer svc.Close()
	defer close(release)
	m := http.NewServeMux()
	if e := registerAdvisor(m, db, svc.URL, "mock", "", false, false); e != nil {
		t.Fatal(e)
	}
	go advisorPost(m, `{"confirm":true}`, nil)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("model was never called")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := db.PingContext(ctx); e != nil {
		t.Fatal("database blocked by model request", e)
	}
	if advisorPost(m, `{"confirm":true}`, nil).Code != 429 {
		t.Fatal("simultaneous request accepted")
	}
}

func TestAdvisorSelectedVersion(t *testing.T) {
	db, _ := setupDispatch(t, t.TempDir()+"/test.db", "")
	if _, e := db.Exec(`UPDATE candidates SET story=1,height=720;
 INSERT INTO plan_versions VALUES('TEST-1','private-source','mp4',2160,0);
 INSERT INTO candidates(code,title,height,classic,qualified,story,subtitles) VALUES('TEST-2','Blocked',2160,0,0,0,0)`); e != nil {
		t.Fatal(e)
	}
	check := func(height int) {
		t.Helper()
		options, ids, e := advisorCandidates(context.Background(), db, "", false)
		if e != nil {
			t.Fatal(e)
		}
		if height == 0 && len(options) == 0 && len(ids) == 0 {
			return
		}
		if len(options) != 1 || len(ids) != 1 || ids[0] != 1 || options[0].Quality != height || options[0].Index != 1 {
			t.Fatal(options, ids)
		}
	}
	check(1080)
	if _, e := db.Exec("UPDATE candidates SET story=0"); e != nil {
		t.Fatal(e)
	}
	check(2160)
	if _, e := db.Exec("DELETE FROM plan_versions"); e != nil {
		t.Fatal(e)
	}
	check(0)
}

func TestAdvisorCompletionBudget(t *testing.T) {
	for _, model := range []string{"gpt-5", "gpt-6-example", "gpt-10.1", "o3-mini"} {
		if advisorBudgetField(model) != "max_completion_tokens" {
			t.Fatal(model)
		}
	}
	for _, model := range []string{"mock", "gpt-4o", "other-local"} {
		if advisorBudgetField(model) != "max_tokens" {
			t.Fatal(model)
		}
	}
}
