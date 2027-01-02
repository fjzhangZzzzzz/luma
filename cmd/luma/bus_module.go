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
const {movies}=await getMoviesByPage({})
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
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", busModuleRunner)
	cmd.Dir = filepath.Dir(module)
	cmd.Env = publicCommandEnv()
	if publicCode.MatchString(top) {
		cmd.Env = append(cmd.Env, "LUMA_PUBLIC_PICK="+top)
	}
	data, e := cmd.Output()
	if e != nil {
		return discoveryIssue("unavailable")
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
	detail, ok := syndicationCandidate(batch.Title, candidateFeatures{})
	if (!seen[batch.ID] && (top == "" || batch.ID != top)) || !ok || detail.Code != batch.ID || len(batch.Rows) == 0 {
		return discoveryIssue("versions")
	}
	if e := busHints(db, batch.ID, batch.Rows); e != nil {
		return e
	}
	if check {
		return crossCheckBus(ctx, db, batch.ID, batch.Rows)
	}
	return nil
}
