package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const privateFolder = ".luma-private"

var errPrivateScope = errors.New("incompatible library scope")

// The reserved directory is skipped by ordinary recursive scans. Also reject
// explicit roots inside it, including aliases via symlinks.
func privatePath(name string) (bool, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return false, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return false, err
	}
	for _, p := range []string{abs, resolved} {
		for {
			if strings.EqualFold(filepath.Base(p), privateFolder) {
				return true, nil
			}
			parent := filepath.Dir(p)
			if parent == p {
				break
			}
			p = parent
		}
	}
	return false, nil
}

func validPrivateRoot(folder, db string) bool {
	if !filepath.IsAbs(folder) || !filepath.IsAbs(db) || strings.ContainsAny(db, "?#") {
		return false
	}
	dir, err := filepath.EvalSymlinks(folder)
	return err == nil && filepath.Base(dir) == privateFolder && filepath.Base(filepath.Clean(folder)) == privateFolder
}

// Check the binding in the same transaction that indexes the library. A
// restored private database must not become a family database on the next run.
func checkLibraryScope(tx *sql.Tx, private bool) error {
	var marked, used bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='private_library'),
 EXISTS(SELECT 1 FROM sqlite_master WHERE name NOT LIKE 'sqlite_%')`).Scan(&marked, &used); err != nil {
		return err
	}
	if marked == private {
		return nil
	}
	if !private || used {
		return errPrivateScope
	}
	_, err := tx.Exec("CREATE TABLE private_library(id INTEGER PRIMARY KEY)")
	return err
}

// Enrich only the dedicated catalog, after normal catalog translation.
// Candidate text never consumes a network translation budget.
func privateImportDetails(db *sql.DB, items []item, endpoint, model string, covers *os.Root) error {
	if err := initQueue(db); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkLibraryScope(tx, true); err != nil {
		return err
	}
	if err = matchPrivateCloud(tx, items); err != nil {
		return err
	}
	if err = fillImportEvidence(tx, items, privatePoster(covers)); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err := translateCatalog(context.Background(), db, items, endpoint, model, "", 0); err != nil {
		log.Print("Private translation cache unavailable; keeping original plots")
	}
	return nil
}

func privateLibraryUI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localAdminRequest(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/v1/library" {
			w.Header().Set("X-Luma-Private", "1")
		}
		next.ServeHTTP(w, r)
	})
}

// Private sessions have a separate password, cookie name and session table.
// No plaintext fallback or second listener is created.
func privateWeb(next http.Handler, addr, password string) (http.Handler, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return nil, errPrivateScope
	}
	h, err := authenticatedWeb(privateLibraryUI(next), addr, password)
	if err != nil {
		return nil, err
	}
	a := h.(*webAccess)
	a.private = true
	a.cookie = "__Host-luma-private-" + port
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(peer).IsLoopback() {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Permissions-Policy", "picture-in-picture=(), display-capture=()")
		a.ServeHTTP(w, r)
	}), nil
}

// Nested folders require explicit opt-in. Signed streams stay in memory.
func (s *previewSource) libraryItems(recursive bool) ([]item, error) {
	if recursive {
		return remoteTree(s.base, s.dir, s.token)
	}
	rows, err := remote(s.base, s.dir, s.token)
	if err != nil {
		return nil, err
	}
	for _, v := range rows {
		if !validRemoteSegment(v.Name) {
			return nil, unavailable
		}
	}
	return rows, nil
}

func privateCloudCode(source, name string) string {
	if source != "OpenList" {
		return ""
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	v, ok := syndicationCandidate(stem, candidateFeatures{})
	if !ok {
		return ""
	}
	return v.Code
}

const privateScorePattern = `([0-9](?:\.[0-9]+)?|10(?:\.0+)?)`

var privateScorePrefix = regexp.MustCompile(`^\[` + privateScorePattern + `(?: ` + privateScorePattern + `)?\] (` + feedCode.String() + `)`)

// These display hints never participate in candidate qualification.
func privateFilenameRatings(name, code string) []candidateRating {
	m := privateScorePrefix.FindStringSubmatch(name)
	if m == nil || !strings.EqualFold(m[3], code) {
		return nil
	}
	var out []candidateRating
	for i, source := range []string{"JAVLibrary", "JAVBus"} {
		if m[i+1] == "" {
			break
		}
		score, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil || score <= 0 || score > 10 {
			return nil
		}
		out = append(out, candidateRating{Source: source, Score: score})
	}
	return out
}

// A unique filename match offers playback only. It does not establish delivery,
// change approval, or create import evidence.
func matchPrivateCloud(tx *sql.Tx, items []item) error {
	byCode := map[string]*item{}
	for i := range items {
		x := &items[i]
		code := privateCloudCode(x.Source, x.Name)
		if code == "" {
			continue
		}
		if _, exists := byCode[code]; exists {
			byCode[code] = nil
		} else {
			byCode[code] = x
		}
	}
	if len(byCode) == 0 {
		return nil
	}
	for code, x := range byCode {
		if x != nil {
			x.details.PrivateFilenameRatings = privateFilenameRatings(x.Name, code)
		}
	}
	rows, err := tx.Query(`SELECT c.code,c.title,coalesce(f.features,'{}') FROM candidates c LEFT JOIN candidate_features f ON f.candidate=c.id WHERE c.status='pending'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var code, title, raw string
		if err := rows.Scan(&code, &title, &raw); err != nil {
			return err
		}
		x := byCode[code]
		if x == nil {
			continue
		}
		var f candidateFeatures
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return err
		}
		x.details.PrivateCode = code
		if len(f.Ratings) > 0 {
			x.details.PrivateRatings = f.Ratings
		}
		if title == "" {
			title = x.details.Title
		}
		if title == "" {
			title = code
		}
		x.details.Title = title
		if len(f.Actors) > 0 {
			x.details.Actors = f.Actors
		}
		if len(f.Genres) > 0 {
			x.details.Genres = f.Genres
		}
		if f.Plot != "" {
			x.details.Plot = f.Plot
		}
	}
	return rows.Err()
}
