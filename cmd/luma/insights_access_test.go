package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInsightsListenerIsolation(t *testing.T) {
	db, err := openStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	shared := server(nil, db)
	local := loopbackPort("127.0.0.1:18515", localInsights(shared))
	for _, tc := range []struct {
		handler http.Handler
		host    string
		want    int
		header  string
	}{{shared, "127.0.0.1:18096", 404, ""}, {local, "127.0.0.1:18515", 200, "1"}} {
		for _, route := range []string{"library", "insights"} {
			r := httptest.NewRequest("GET", "http://"+tc.host+"/api/v1/"+route, nil)
			r.RemoteAddr = "127.0.0.1:39000"
			w := httptest.NewRecorder()
			tc.handler.ServeHTTP(w, r)
			if route == "library" {
				if w.Code != 200 || w.Header().Get("X-Luma-Insights") != tc.header {
					t.Fatal(tc.host, w.Code)
				}
			} else if w.Code != tc.want {
				t.Fatal(tc.host, w.Code)
			}
		}
	}
}
