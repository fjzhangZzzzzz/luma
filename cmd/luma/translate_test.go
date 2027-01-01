package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTranslateCatalog(t *testing.T) {
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RequestURI() != "/v1/chat/completions" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("request headers or route")
		}
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if json.Unmarshal(raw, &payload) != nil || payload.Model != "demo" || len(payload.Messages) != 2 || payload.Messages[1].Role != "user" || payload.Messages[1].Content != "A pilot flies." || strings.Contains(string(raw), "PRIVATE") {
			t.Error("unexpected request fields")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"飞行员驾驶飞机。"},"finish_reason":"stop"}]}`)
	}))
	defer svc.Close()
	db, err := openStore(filepath.Join(t.TempDir(), "demo.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items := []item{
		{details: metadata{Plot: "中文剧情 PRIVATE"}},
		{details: metadata{Plot: "/PRIVATE/film.mp4"}},
		{details: metadata{Plot: " "}},
		{ID: "PRIVATE", Name: "PRIVATE", Source: "PRIVATE", details: metadata{Plot: " A pilot flies. ", Title: "PRIVATE", Actors: []string{"PRIVATE"}, Genres: []string{"PRIVATE"}}},
		{details: metadata{Plot: "A pilot flies."}},
		{details: metadata{Plot: "Another plot."}},
	}
	if err = translateCatalog(context.Background(), db, items, svc.URL, "demo", "synthetic", 1); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || items[3].details.OriginalPlot != " A pilot flies. " || items[4].details.Plot != "飞行员驾驶飞机。" || items[5].details.OriginalPlot != "" {
		t.Fatal("original, deduplication or budget")
	}
	fresh := []item{{details: metadata{Plot: "A pilot flies."}}}
	if err = translateCatalog(context.Background(), db, fresh, svc.URL+"/v1", "demo", "", 0); err != nil || fresh[0].details.Plot != "飞行员驾驶飞机。" {
		t.Fatal("cache-only lookup failed")
	}
	fresh[0].details = metadata{Plot: "A pilot flies."}
	if err = translateCatalog(context.Background(), db, fresh, svc.URL, "different", "", 0); err != nil || fresh[0].details.OriginalPlot != "" || calls.Load() != 1 {
		t.Fatal("model isolation")
	}
}

func TestTranslateSafety(t *testing.T) {
	for _, raw := range []string{"http://192.0.2.1", "http://localhost", "https://user@example.invalid", "https://example.invalid/?token=bad", "file:///tmp"} {
		if _, err := translationURL(raw); err == nil {
			t.Fatal("unsafe endpoint")
		}
	}
	if !needsTranslation("旅が始まる") || !needsTranslation("A flight") || needsTranslation("一个故事") || needsTranslation(strings.Repeat("a", 16385)) {
		t.Fatal("language filter")
	}
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", 307)
	}))
	defer svc.Close()
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items := []item{{details: metadata{Plot: "Synthetic PRIVATE"}}}
	if err = translateCatalog(context.Background(), db, items, "", "model", "", 1); err != nil || calls.Load() != 0 {
		t.Fatal("disabled mode")
	}
	err = translateCatalog(context.Background(), db, items, svc.URL, "model", "", 1)
	if err != translationFailed || items[0].details.Plot != "Synthetic PRIVATE" || calls.Load() != 1 {
		t.Fatal("redirect or fallback")
	}
}

func TestTranslateRejectsBadOutput(t *testing.T) {
	for _, body := range []string{"not json", `{"choices":[]}`, `{"choices":[{"message":{"content":"English"}}]}`, `{"choices":[{"message":{"content":"截断"},"finish_reason":"length"}]}`, strings.Repeat("x", 129<<10)} {
		svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		_, err := requestTranslation(context.Background(), svc.Client(), svc.URL, "demo", "", "Plot")
		svc.Close()
		if err != translationFailed {
			t.Fatal("invalid response accepted")
		}
	}
}
