package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVerifiedReceiver(t *testing.T) {
	const content = "abcdef"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	for _, tc := range []struct {
		name, data string
		status     int
	}{
		{"verified", content, 204},
		{"checksum", "abcdeg", 502},
		{"short", "abcde", 502},
		{"long", "abcdefg", 502},
		{"redirect", "", 502},
		{"existing", content, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/file" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Origin") != "" {
					t.Error("unexpected request to source")
				}
				if tc.name == "redirect" {
					http.Redirect(w, r, "/other", 302)
					return
				}
				fmt.Fprint(w, tc.data)
			}))
			defer src.Close()
			dir := t.TempDir()
			db, mux := setupDispatch(t, filepath.Join(dir, "db.sqlite"), "")
			cfg := filepath.Join(dir, "sources.json")
			row := fmt.Sprintf(`[{"sourceId":"opaque_1","target":"TEST-1.mkv","url":"%s/file","bytes":6,"sha256":"%s"}]`, src.URL, digest)
			if err := os.WriteFile(cfg, []byte(row), 0600); err != nil {
				t.Fatal(err)
			}
			stageDir := t.TempDir()
			stage, err := os.OpenRoot(stageDir)
			if err != nil {
				t.Fatal(err)
			}
			defer stage.Close()
			receiver, err := newReceiver(cfg, stage, 1024)
			if err != nil {
				t.Fatal(err)
			}
			handler := receiver.wrap(mux, db)
			post := func(remote, hash string, want int) {
				t.Helper()
				const origin = "http://127.0.0.1:18096"
				r := httptest.NewRequest("POST", origin+"/api/v1/dispatch", strings.NewReader(dispatchTestBody))
				r.RemoteAddr = remote + ":9000"
				r.Header.Set("Origin", origin)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer synthetic-private")
				r.Header.Set("Cookie", "session=synthetic-private")
				if hash != "" {
					r.Header.Set("X-Luma-Expected-SHA256", hash)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				reply := fmt.Sprint(w.Header()) + w.Body.String()
				if strings.Contains(reply, src.URL) || strings.Contains(reply, "synthetic-private") {
					t.Fatal("sensitive dispatch response")
				}
				if w.Code != want {
					t.Fatalf("dispatch status %d, want %d", w.Code, want)
				}
			}
			const local = "127.0.0.1"
			post(local, digest, 409)
			if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
				t.Fatal(err)
			}
			post("192.0.2.1", digest, 403)
			post(local, "", 409)
			post(local, strings.Repeat("0", 64), 409)
			if calls.Load() != 0 {
				t.Fatal("source accessed before valid confirmation")
			}
			target := filepath.Join(stageDir, "TEST-1.mkv")
			if tc.name == "existing" {
				if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			post(local, digest, tc.status)
			post(local, digest, 409)
			entries, err := os.ReadDir(stageDir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name != "existing" && calls.Load() != 1 {
				t.Fatalf("source requests %d", calls.Load())
			}
			if tc.status == 502 {
				if len(entries) != 0 {
					t.Fatal("failed transfer left staging files")
				}
				return
			}
			want := content
			if tc.name == "existing" {
				want = "original"
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != want || len(entries) != 1 {
				t.Fatalf("unexpected staging result: %v", err)
			}
		})
	}
}

func TestReceiverOfflineRecovery(t *testing.T) {
	db, _ := setupDispatch(t, filepath.Join(t.TempDir(), "state.sqlite"), "")
	if _, err := db.Exec("UPDATE candidates SET status='approved'"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	entry := delivery{dispatchPayload: dispatchPayload{SourceID: "opaque_1", Target: "TEST-1.mkv"}, Bytes: 6, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))}
	x := receiver{files: map[string]delivery{entry.SourceID: entry}, stage: root}
	if code := reserveDispatch(db, dispatchRequest{ID: 1, Confirm: true, dispatchPayload: entry.dispatchPayload}, entry.receipt()); code != 0 {
		t.Fatal(code)
	}
	check := func(want string) {
		t.Helper()
		if err := x.recoverPublished(db); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := db.QueryRow("SELECT status FROM dispatch_outbox WHERE candidate=1").Scan(&status); err != nil || status != want {
			t.Fatal(status, err)
		}
	}
	check("unknown")
	for _, data := range []string{"badbad", "abcdef"} {
		if err := os.WriteFile(filepath.Join(dir, entry.Target), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if data == "badbad" {
			check("unknown")
		} else {
			check("accepted")
			check("accepted")
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM candidate_events WHERE action='dispatch-accepted'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestReceiverRejectsUntrustedManifest(t *testing.T) {
	dir := t.TempDir()
	stage, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	cfg := filepath.Join(dir, "manifest.json")
	row := `{"sourceId":"opaque_1","target":"TEST-1.mkv","url":"https://media.example/file","bytes":6,"sha256":"bef57ec7f53a6d40beb640a780a639c83bc29ac8a9816f1fc6c5c6dcd93c4721"}`
	for _, bad := range []string{row + "," + row, strings.Replace(row, "https:", "http:", 1), strings.Replace(row, "TEST-1", "../TEST-1", 1), strings.Replace(row, "/file", "/file?secret=1", 1), strings.Replace(row, "6,", "7,", 1), strings.Replace(row, "6,", `6,"bytes":6,`, 1), strings.Replace(row, "bef57", "BEF57", 1)} {
		if err := os.WriteFile(cfg, []byte("["+bad+"]"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := newReceiver(cfg, stage, 6); err == nil {
			t.Fatal("invalid manifest accepted")
		}
	}
}
