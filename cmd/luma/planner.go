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

// 提供的目录代表完整快照。与 active 一样，快照绑定到 openStore 的
// 唯一 SQLite 连接，重启后即消失。
const versionsDDL = `CREATE TEMP TABLE IF NOT EXISTS plan_versions(
 code TEXT NOT NULL,source_id TEXT NOT NULL,ext TEXT NOT NULL,height INTEGER NOT NULL,subtitles INTEGER NOT NULL,
 PRIMARY KEY(code,source_id,ext,height,subtitles));
 ` + hintsDDL + `;
 CREATE TEMP TABLE IF NOT EXISTS plan_sizes(source_id TEXT PRIMARY KEY, bytes INTEGER NOT NULL);
 CREATE TEMP TABLE IF NOT EXISTS plan_snapshot(revision TEXT NOT NULL)`

// 联系服务商前先撤下旧清单。网络读写期间不保持事务开启。
// 若数据缺失或格式错误，则没有可供派发的清单，
// 已保存的候选决策仍然保留。
func refreshVersions(ctx context.Context, db *sql.DB, endpoint string) error {
	if _, err := db.Exec(versionsDDL + "; DELETE FROM temp.index_hints WHERE source=''; DELETE FROM temp.plan_sizes; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot; INSERT INTO temp.plan_snapshot VALUES('')"); err != nil {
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

// 操作员可为每个可信来源一次性声明分辨率和字幕信息。
// 不得将私有 URL 或哈希值写入规划表。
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
	if _, err = tx.Exec(versionsDDL + "; DELETE FROM temp.index_hints WHERE source=''; DELETE FROM temp.plan_sizes; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot"); err != nil {
		return err
	}
	if err = readVersions(tx, data); err != nil {
		return err
	}
	for id, file := range x.files {
		if file.Bytes > 0 {
			if _, err = tx.Exec("INSERT INTO temp.plan_sizes VALUES(?,?)", id, file.Bytes); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("INSERT INTO temp.plan_snapshot VALUES(?)", rand.Text()); err != nil {
		return err
	}
	return tx.Commit()
}

// 读取替代清单前先撤下当前清单。
// 更新格式错误时不得继续派发旧计划。
func refreshLocalVersions(db *sql.DB, root string) error {
	if _, err := db.Exec(versionsDDL + "; DELETE FROM temp.index_hints WHERE source=''; DELETE FROM temp.plan_sizes; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot; INSERT INTO temp.plan_snapshot VALUES('')"); err != nil {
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
	if _, e = tx.Exec("DELETE FROM temp.index_hints WHERE source=''; DELETE FROM temp.plan_sizes; DELETE FROM temp.plan_versions; DELETE FROM temp.plan_snapshot"); e != nil {
		return e
	}
	hasIndex, hasManifest := false, false
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), ".") && strings.HasSuffix(strings.ToLower(f.Name()), ".torznab.xml") {
			if !f.Type().IsRegular() {
				return errFeed
			}
			hasIndex = true
			if e = readIndexHints(tx, sidecar(dir, f.Name(), 4<<20)); e != nil {
				return e
			}
			continue
		}
		if strings.HasPrefix(f.Name(), ".") || !strings.EqualFold(path.Ext(f.Name()), ".json") {
			continue
		}
		if !f.Type().IsRegular() {
			return errFeed
		}
		hasManifest = true
		if e = readVersions(tx, sidecar(dir, f.Name(), 4<<20)); e != nil {
			return e
		}
	}
	if hasIndex && !hasManifest {
		// 只有明确的索引目录才省略版本规划。空清单或缺失快照仍须阻断版本选择。
		if _, e = tx.Exec("DROP TABLE temp.plan_versions"); e != nil {
			return e
		}
		return tx.Commit()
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
			Bytes               *int64
		}
		if n >= 10000 || d.Decode(&in) != nil || in.Height == nil || in.Subtitles == nil {
			return errFeed
		}
		v := planVersion{planCode(in.Code), in.SourceID, strings.ToLower(strings.TrimPrefix(in.Ext, ".")), *in.Height, *in.Subtitles}
		if !v.valid() {
			return errFeed
		}
		if in.Bytes != nil {
			if *in.Bytes <= 0 || *in.Bytes > (1<<53)-1 {
				return errFeed
			}
			// 同一来源在一个快照中只能声明一种大小，冲突时整批失效。
			result, err := tx.Exec("INSERT INTO temp.plan_sizes VALUES(?,?) ON CONFLICT(source_id) DO UPDATE SET bytes=excluded.bytes WHERE bytes=excluded.bytes", v.SourceID, *in.Bytes)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return errFeed
			}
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

const titleConflictReason = "发行方标题不同，作品身份待核"

// 待处理预览与最终派发决策共用同一套选择逻辑。
// 只有 readPlanTx 向派发流程返回可执行的计划。
func plansForStatus(tx *sql.Tx, status string) ([]planEntry, error) {
	return candidatePlans(tx, status, 0)
}

// 周榜临时版本没有静态清单，仍须检查已入库作品和身份冲突。
func candidatePlans(tx *sql.Tx, status string, weeklyID int64) ([]planEntry, error) {
	var e error
	versions := map[string][]planVersion{}
	counts := map[string]int{}
	var present bool
	if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_temp_master WHERE type='table' AND name='plan_versions')").Scan(&present); e != nil {
		return nil, e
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
	rows, e = tx.Query("SELECT id,code,classic,qualified,story,json_extract(f.features,'$.publisherTitle') IS NOT NULL FROM candidates LEFT JOIN candidate_features f ON f.candidate=candidates.id WHERE status=? ORDER BY id", status)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []planEntry{}
	for rows.Next() {
		var q queueItem
		var conflict bool
		if e = rows.Scan(&q.ID, &q.Code, &q.Classic, &q.Qualified, &q.Story, &conflict); e != nil {
			return nil, e
		}
		// 未配置版本来源时仅展示已知身份冲突，不改变其他候选的排序。
		if status == "pending" && !present && !conflict && q.ID != weeklyID {
			continue
		}
		entry := choosePlan(q, versions[q.Code], counts, existing[q.Code])
		if conflict {
			entry = planEntry{ID: q.ID, Code: q.Code, Blocked: true, Reason: titleConflictReason}
		} else if revision.Valid && revision.String == "" {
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
