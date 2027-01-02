package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 上游模块只从公开列表选择作品，进程不接收用户偏好、片库编号或访问令牌。
const busModuleRunner = `
import {getMoviesByPage,getMovieDetail,getMovieMagnets} from './javbus-parser.js'
const {movies}=process.env.LUMA_DETAIL_ONLY?{movies:[]}:await getMoviesByPage({})
const list=movies.slice(0,40).map(({id,title})=>({id,title}))
const id=process.env.LUMA_PUBLIC_PICK||list.find(m=>/^[A-Z]{2,12}-[0-9]{3,5}$/.test(m.id))?.id
let title='',rows=[]
try{
 if(id){
 const m=await getMovieDetail(id)
 title=m.title
 if(title.toUpperCase().includes(id)&&/^[0-9]{1,20}$/.test(m.gid)&&/^[01]$/.test(m.uc)){
 rows=(await getMovieMagnets({movieId:id,gid:m.gid,uc:m.uc})).slice(0,100)
 }
 }
}catch{}
process.stdout.write(JSON.stringify({list,id,title,rows}))
`

func refreshBusModule(ctx context.Context, db *sql.DB, module, top string, check bool) error {
	return runBusModule(ctx, db, module, top, check, false)
}
func runBusModule(ctx context.Context, db *sql.DB, module, top string, check, only bool) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", busModuleRunner)
	cmd.Dir = filepath.Dir(module)
	cmd.Env = publicCommandEnv()
	if only {
		if !publicCode.MatchString(top) {
			return errCandidate
		}
		cmd.Env = append(cmd.Env, "LUMA_DETAIL_ONLY=1")
	}
	if publicCode.MatchString(top) {
		cmd.Env = append(cmd.Env, "LUMA_PUBLIC_PICK="+top)
	}
	data, e := cmd.Output()
	if e != nil {
		return discoveryIssue("unavailable")
	}
	if only {
		var batch struct {
			ID, Title string
			Rows      []busRow
		}
		if len(data) > 2<<20 || json.Unmarshal(data, &batch) != nil || batch.ID != top || len(batch.Rows) > 100 {
			return errCandidate
		}
		return applyBusDetail(ctx, db, batch.ID, batch.Title, batch.Rows, check)
	}
	return applyPublicBatch(ctx, db, data, top, check)
}
func publicCommandEnv() []string {
	env := []string{"NODE_ENV=production"}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "SYSTEMROOT", "PATH", "TEMP", "TMP", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY":
			env = append(env, kv)
		}
	}
	return env
}
func applyBusModule(db *sql.DB, data []byte) error {
	return applyPublicBatch(context.Background(), db, data, "", false)
}
func applyPublicBatch(ctx context.Context, db *sql.DB, data []byte, top string, check bool) error {
	var batch struct {
		List      []struct{ ID, Title string }
		ID, Title string
		Rows      []busRow
	}
	if len(data) > 2<<20 || json.Unmarshal(data, &batch) != nil || len(batch.List) > 40 || len(batch.Rows) > 100 {
		return errCandidate
	}
	seen := map[string]bool{}
	var items []feedCandidate
	for _, row := range batch.List {
		if !publicCode.MatchString(row.ID) || seen[row.ID] {
			continue
		}
		fields := map[string]*strings.Builder{"id": {}, "title": {}}
		fields["id"].WriteString(row.ID)
		fields["title"].WriteString(row.Title)
		item, ok := (listingCard{fields: fields}).candidate()
		if !ok {
			continue
		}
		item.MetadataSource = "JAVBus"
		seen[item.Code] = true
		items = append(items, item)
	}
	if len(items) == 0 {
		return errCandidate
	}
	feed, e := json.Marshal(items)
	if e != nil || initQueue(db) != nil || importFeed(db, feed) != nil {
		return errCandidate
	}
	if !seen[batch.ID] && (top == "" || batch.ID != top) {
		return errCandidate
	}
	return applyBusDetail(ctx, db, batch.ID, batch.Title, batch.Rows, check)
}
func applyBusDetail(ctx context.Context, db *sql.DB, id, title string, rows []busRow, check bool) error {
	detail, ok := syndicationCandidate(title, candidateFeatures{})
	if !ok || detail.Code != id || len(rows) == 0 {
		return discoveryIssue("versions")
	}
	if e := busHints(db, id, rows); e != nil {
		return e
	}
	if check {
		return crossCheckBus(ctx, db, id, rows)
	}
	return nil
}
