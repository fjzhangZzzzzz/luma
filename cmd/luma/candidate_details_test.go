package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCandidatePlotConsentAndQuota(t *testing.T) {
	db, e := openStore(filepath.Join(t.TempDir(), "review.sqlite"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = initQueue(db); e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(`INSERT INTO candidates VALUES
 (1,'TEST-1','PRIVATE',1080,0,0,0,0,'pending'),
 (2,'TEST-2','PRIVATE',1080,0,0,0,0,'pending'),
 (3,'TEST-3','PRIVATE',1080,0,0,0,0,'archived'),
 (4,'TEST-4','PRIVATE',1080,0,0,0,0,'pending');
 INSERT INTO candidate_features VALUES
 (1,'{"actors":["PRIVATE"],"plot":"A pilot flies.","ratings":[{"source":"Survey","score":8,"votes":0}]}'),
 (2,'{"plot":"Another story."}'),(3,'{"plot":"Archived."}')`)
	if e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls.Add(1)
		if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "Survey") || !strings.Contains(string(raw), "A pilot flies.") {
			t.Error("unexpected disclosure")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"飞行员起飞。"},"finish_reason":"stop"}]}`)
	}))
	defer provider.Close()
	h := candidateDetails(db, http.NotFoundHandler(), provider.URL, "sample", "", 1)
	check := func(id, body, remote string, want int) string {
		t.Helper()
		path := "http://127.0.0.1:18096/api/v1/candidate-details/" + id
		method := "GET"
		if body != "" {
			method = "POST"
			path += "/translate"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Origin", "http://127.0.0.1:18096")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("id %s got %d want %d", id, rec.Code, want)
		}
		return rec.Body.String()
	}
	const local = "127.0.0.1:5555"
	const ok = `{"confirm":true}`
	check("1", "", "192.0.2.1:1111", 403)
	check("0", "", local, 404)
	check("4", "", local, 200)
	v := check("1", "", local, 200)
	if !strings.Contains(v, `"canTranslate":true`) || !strings.Contains(v, `"votes":0`) {
		t.Fatal(v)
	}
	for _, bad := range []string{`{}`, `{"confirm":false}`, `{"confirm":true,"confirm":true}`, `{"confirm":true,"plot":"other"}`} {
		check("1", bad, local, 400)
	}
	check("3", ok, local, 409)
	if calls.Load() != 0 {
		t.Fatal("unexpected translation")
	}
	check("1", ok, local, 200)
	h = candidateDetails(db, http.NotFoundHandler(), provider.URL, "sample", "", 1)
	v = check("1", "", local, 200)
	if !strings.Contains(v, "飞行员起飞") || !strings.Contains(v, "A pilot flies.") {
		t.Fatal(v)
	}
	check("1", ok, local, 200)
	check("2", ok, local, 429)
	h = candidateDetails(db, http.NotFoundHandler(), provider.URL, "sample", "", 0)
	check("2", ok, local, 409)
	if calls.Load() != 1 {
		t.Fatal("cache miss or limit bypass")
	}
}
