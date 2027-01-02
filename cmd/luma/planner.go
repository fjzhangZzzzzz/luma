package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

type planVersion struct {
	Code      string `json:"code"`
	SourceID  string `json:"sourceId"`
	Ext       string `json:"ext"`
	Height    int    `json:"height"`
	Subtitles bool   `json:"subtitles"`
}

const belowQualityFloor = "没有达到画质要求的版本"
const missingReference = "缺少来源引用"

type planEntry struct {
	Revision  string `json:"revision,omitempty"`
	ID        int64  `json:"id"`
	Code      string `json:"code"`
	Target    string `json:"target"`
	SourceID  string `json:"sourceId"`
	Height    int    `json:"height"`
	Subtitles bool   `json:"subtitles"`
	Blocked   bool   `json:"blocked"`
	Reason    string `json:"reason"`
}

var sourceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var reservedCode = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[0-9]|LPT[0-9])$`)

func planCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) > 64 || !queueCode.MatchString(code) || reservedCode.MatchString(code) {
		return ""
	}
	return queueSeparator.ReplaceAllString(code, "-")
}
func (v planVersion) valid() bool {
	return v.Code != "" && planCode(v.Code) == v.Code && sourceIDPattern.MatchString(v.SourceID) && !strings.Contains(v.Ext, ".") && video("x."+v.Ext) && v.Height >= 0 && v.Height <= 8640
}

// A supplied directory is a full snapshot. Like active, the snapshot is tied
// to openStore's single SQLite connection and disappears on restart.
const versionsDDL = `CREATE TEMP TABLE IF NOT EXISTS plan_versions(
 code TEXT NOT NULL,source_id TEXT NOT NULL,ext TEXT NOT NULL,height INTEGER NOT NULL,subtitles INTEGER NOT NULL,
 PRIMARY KEY(code,source_id,ext,height,subtitles));
 CREATE TEMP TABLE IF NOT EXISTS plan_snapshot(revision TEXT NOT NULL)`

// Withdraw the previous inventory before contacting the provider. There is
// no open transaction during network I/O. Malformed or missing data leaves
// no dispatchable inventory, while candidate decisions remain persistent.
func refreshVersions(ctx context.Context, db *sql.DB, endpoint string) error {
	if _, err := db.Exec(versionsDDL + "; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot; INSERT INTO temp.plan_snapshot VALUES('')"); err != nil {
		return err
	}
	return fetchSubscription(ctx, endpoint, func(data []byte) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = readVersions(tx, data); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE temp.plan_snapshot SET revision=?", rand.Text()); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// An operator can declare resolution and subtitles once, alongside each
// trusted source. Never pass private URLs or hashes into the planning tables.
func receiverVersions(db *sql.DB, x *receiver) error {
	data, err := json.Marshal(x.versions)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(versionsDDL + "; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot"); err != nil {
		return err
	}
	if err = readVersions(tx, data); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO temp.plan_snapshot VALUES(?)", rand.Text()); err != nil {
		return err
	}
	return tx.Commit()
}

// Withdraw the live inventory before reading a replacement. A malformed
// update must not leave earlier plans available for dispatch.
func refreshLocalVersions(db *sql.DB, root string) error {
	if _, err := db.Exec(versionsDDL + "; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot; INSERT INTO temp.plan_snapshot VALUES('')"); err != nil {
		return err
	}
	return importVersions(db, root)
}

func importVersions(db *sql.DB, root string) error {
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() {
		return errFeed
	}
	dir, e := os.OpenRoot(root)
	if e != nil {
		return errFeed
	}
	defer dir.Close()
	files, e := fs.ReadDir(dir.FS(), ".")
	if e != nil {
		return errFeed
	}
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(versionsDDL); e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot"); e != nil {
		return e
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".") || !strings.EqualFold(path.Ext(f.Name()), ".json") {
			continue
		}
		if !f.Type().IsRegular() {
			return errFeed
		}
		if e = readVersions(tx, sidecar(dir, f.Name(), 4<<20)); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("INSERT INTO temp.plan_snapshot VALUES(?)", rand.Text()); e != nil {
		return e
	}
	return tx.Commit()
}

func readVersions(tx *sql.Tx, data []byte) error {
	if !utf8.Valid(data) {
		return errFeed
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	tok, e := d.Token()
	if e != nil || tok != json.Delim('[') {
		return errFeed
	}
	for n := 0; d.More(); n++ {
		var in struct {
			Code, SourceID, Ext string
			Height              *int
			Subtitles           *bool
		}
		if n >= 10000 || d.Decode(&in) != nil || in.Height == nil || in.Subtitles == nil {
			return errFeed
		}
		v := planVersion{planCode(in.Code), in.SourceID, strings.ToLower(strings.TrimPrefix(in.Ext, ".")), *in.Height, *in.Subtitles}
		if !v.valid() {
			return errFeed
		}
		if _, e = tx.Exec("INSERT INTO temp.plan_versions VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING", v.Code, v.SourceID, v.Ext, v.Height, v.Subtitles); e != nil {
			return e
		}
	}
	if tok, e = d.Token(); e != nil || tok != json.Delim(']') || d.Decode(new(any)) != io.EOF {
		return errFeed
	}
	return nil
}

func registerPlanner(mux *http.ServeMux, db *sql.DB) {
	mux.HandleFunc("GET /api/v1/plan", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		entries, e := readPlan(db)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(entries)
	})
}

func readPlan(db *sql.DB) ([]planEntry, error) {
	tx, e := db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	return readPlanTx(tx)
}

func readPlanTx(tx *sql.Tx) ([]planEntry, error) {
	return plansForStatus(tx, "approved")
}

// Keep pending previews on the same chooser as the final dispatch decision.
// Only readPlanTx returns actionable plans to the dispatch path.
func plansForStatus(tx *sql.Tx, status string) ([]planEntry, error) {
	var e error
	versions := map[string][]planVersion{}
	counts := map[string]int{}
	var present bool
	if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_temp_master WHERE type='table' AND name='plan_versions')").Scan(&present); e != nil {
		return nil, e
	}
	if status == "pending" && !present {
		return nil, nil
	}
	var revision sql.NullString
	if present {
		if e = tx.QueryRow("SELECT (SELECT revision FROM temp.plan_snapshot LIMIT 1)").Scan(&revision); e != nil {
			return nil, e
		}
		rows, e := tx.Query("SELECT code,source_id,ext,height,subtitles FROM temp.plan_versions ORDER BY source_id")
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		for rows.Next() {
			var v planVersion
			if e = rows.Scan(&v.Code, &v.SourceID, &v.Ext, &v.Height, &v.Subtitles); e != nil {
				return nil, e
			}
			counts[v.SourceID]++
			versions[v.Code] = append(versions[v.Code], v)
		}
		if e = rows.Err(); e != nil {
			return nil, e
		}
	}
	existing := map[string]bool{}
	rows, e := tx.Query("SELECT name,source,EXISTS(SELECT 1 FROM sqlite_master WHERE name='private_library') FROM media JOIN active USING(id)")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var name, source string
		var private bool
		if e = rows.Scan(&name, &source, &private); e != nil {
			return nil, e
		}
		existing[planCode(strings.TrimSuffix(name, path.Ext(name)))] = true
		if private {
			if code := privateCloudCode(source, name); code != "" {
				existing[code] = true
			}
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows, e = tx.Query("SELECT id,code,classic,qualified,story FROM candidates WHERE status=? ORDER BY id", status)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []planEntry{}
	for rows.Next() {
		var q queueItem
		if e = rows.Scan(&q.ID, &q.Code, &q.Classic, &q.Qualified, &q.Story); e != nil {
			return nil, e
		}
		entry := choosePlan(q, versions[q.Code], counts, existing[q.Code])
		if revision.Valid && revision.String == "" {
			entry = planEntry{ID: q.ID, Code: q.Code, Blocked: true, Reason: "版本清单暂不可用，请稍后重新核对"}
		} else if !entry.Blocked {
			entry.Revision = revision.String
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

func choosePlan(q queueItem, versions []planVersion, counts map[string]int, exists bool) planEntry {
	p := planEntry{ID: q.ID, Code: q.Code, Blocked: true}
	switch {
	case q.Code == "" || q.Code != planCode(q.Code):
		p.Code = ""
		p.Reason = "编号不安全"
	case exists:
		p.Reason = "媒体库已有相同编号"
	case len(versions) == 0:
		p.Reason = missingReference
	default:
		var best planVersion
		for _, v := range versions {
			if !v.valid() || v.Code != q.Code {
				p.Reason = "来源信息不安全"
				return p
			}
			if counts[v.SourceID] > 1 {
				p.Reason = "来源引用冲突"
				return p
			}
			if v.Height < 720 || (v.Height < 1080 && !q.Qualified && !q.Classic) {
				continue
			}
			if best.SourceID == "" || betterVersion(v, best, q.Story) {
				best = v
			}
		}
		if best.SourceID == "" {
			p.Reason = belowQualityFloor
			return p
		}
		p.Blocked = false
		p.Target = q.Code + "." + best.Ext
		p.SourceID, p.Height, p.Subtitles = best.SourceID, best.Height, best.Subtitles
		if q.Story {
			p.Reason = "剧情片优先中文字幕，再比较画质"
		} else {
			p.Reason = "优先画质，再比较中文字幕"
		}
	}
	return p
}

func betterVersion(a, b planVersion, story bool) bool {
	if story && a.Subtitles != b.Subtitles {
		return a.Subtitles
	}
	if a.Height != b.Height {
		return a.Height > b.Height
	}
	if a.Subtitles != b.Subtitles {
		return a.Subtitles
	}
	return a.SourceID < b.SourceID
}
