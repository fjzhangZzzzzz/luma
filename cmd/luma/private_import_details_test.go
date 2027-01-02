package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPrivateImportDetails(t *testing.T) {
	var calls atomic.Int32
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, `{"choices":[{"message":{"content":"飞行员驾驶飞机。"},"finish_reason":"stop"}]}`)
	}))
	defer svc.Close()
	for _, private := range []bool{false, true} {
		db, err := openScopedStore(":memory:", nil, private)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err = initQueue(db); err != nil {
			t.Fatal(err)
		}
		if err = importFeed(db, []byte(`[{"code":"TEST-1","actors":["Actor"],"genres":["Drama"],"plot":"A pilot flies."}]`)); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`UPDATE candidates SET status='approved';
 INSERT INTO import_evidence SELECT 'media',id,50,60 FROM candidates`); err != nil {
			t.Fatal(err)
		}
		fresh := func() []item {
			return []item{{ID: "media", details: metadata{matchesImport: func(s, m int64) bool { return s == 50 && m == 60 }}}}
		}
		items := fresh()
		if !private {
			if privateImportDetails(db, items, svc.URL, "demo", nil) != errPrivateScope || items[0].details.Plot != "" {
				t.Fatal("family scope")
			}
			continue
		}
		load := func(x []item, model string) metadata {
			t.Helper()
			if err := privateImportDetails(db, x, svc.URL, model, nil); err != nil {
				t.Fatal(err)
			}
			return x[0].details
		}
		m := load(items, "demo")
		if m.Plot != "A pilot flies." || len(m.Actors) != 1 || len(m.Genres) != 1 || calls.Load() != 0 {
			t.Fatal("missing fallback or unexpected request")
		}
		if err := translateCatalog(context.Background(), db, items, svc.URL, "demo", "", 1); err != nil {
			t.Fatal(err)
		}
		m = load(fresh(), "demo")
		if m.Plot != "飞行员驾驶飞机。" || m.OriginalPlot != "A pilot flies." {
			t.Fatal("missing cached translation")
		}
		if load(fresh(), "changed").Plot != "A pilot flies." {
			t.Fatal("stale model")
		}
		x := fresh()
		x[0].details.Plot = "A different story."
		x[0].details.Actors = []string{"Existing"}
		m = load(x, "demo")
		if m.Plot != "A different story." || m.Actors[0] != "Existing" {
			t.Fatal("sidecar overwritten")
		}
		if _, err = db.Exec("UPDATE import_evidence SET modified=61"); err != nil {
			t.Fatal(err)
		}
		if m = load(fresh(), "demo"); m.Plot != "" || len(m.Actors) != 0 || calls.Load() != 1 {
			t.Fatal("stale or repeated translation")
		}
	}
}
