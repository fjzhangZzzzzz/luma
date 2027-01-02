package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

type cloudOps struct{ base, token string }

func cloudLeaf(s string) bool {
	return utf8.ValidString(s) && validRemoteSegment(s) && strings.TrimSpace(s) == s
}

func cloudDirectory(dir string) bool {
	if !strings.HasPrefix(dir, "/") {
		return false
	}
	for _, part := range strings.Split(dir[1:], "/") {
		if !cloudLeaf(part) {
			return false
		}
	}
	return true
}

func (o cloudOps) valid() bool {
	u, err := url.Parse(o.base)
	return err == nil && u.Hostname() != "" && u.User == nil && o.base == u.Scheme+"://"+u.Host &&
		(u.Scheme == "https" || u.Scheme == "http" && u.Hostname() == "127.0.0.1") && strings.TrimSpace(o.token) != ""
}

func (o cloudOps) list(ctx context.Context, dir string) ([]cloudFile, error) {
	if !o.valid() || !cloudDirectory(dir) {
		return nil, unavailable
	}
	var files []cloudFile
	invalid := false
	_, err := remoteEntries(ctx, o.base, dir, o.token, nil, false, false, nil, func(name string, size int64, isDir bool) {
		if !cloudLeaf(name) {
			invalid = true
		}
		files = append(files, cloudFile{Name: name, Size: size, Dir: isDir})
	})
	if err != nil || invalid {
		return nil, unavailable
	}
	return files, nil
}

// 移动可能只返回任务已创建。调用方必须再核对两端，不能据此登记入库。
func (o cloudOps) post(ctx context.Context, action string, body map[string]any, data any) error {
	if !o.valid() {
		return unavailable
	}
	b, err := json.Marshal(body)
	if err != nil {
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/fs/"+action, bytes.NewReader(b))
	if err != nil {
		return unavailable
	}
	req.Header.Set("Authorization", o.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return unavailable
	}
	var reply struct {
		Code int
		Data json.RawMessage
	}
	const limit = 1 << 20
	b, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit || json.Unmarshal(b, &reply) != nil || reply.Code != 200 {
		return unavailable
	}
	if data != nil && json.Unmarshal(reply.Data, data) != nil {
		return unavailable
	}
	return nil
}

func (o cloudOps) rename(ctx context.Context, dir, from, to string) error {
	if !cloudDirectory(dir) || !cloudLeaf(from) || !cloudLeaf(to) || strings.EqualFold(from, to) {
		return unavailable
	}
	return o.post(ctx, "rename", map[string]any{"path": path.Join(dir, from), "name": to, "overwrite": false}, nil)
}

func (o cloudOps) move(ctx context.Context, src, dst, name string) error {
	if !cloudDirectory(src) || !cloudDirectory(dst) || strings.EqualFold(src, dst) || !cloudLeaf(name) {
		return unavailable
	}
	return o.post(ctx, "move", map[string]any{"src_dir": src, "dst_dir": dst, "names": []string{name}, "overwrite": false}, nil)
}

func (o cloudOps) remove(ctx context.Context, dir string, names []string) error {
	if !cloudDirectory(dir) || len(names) == 0 {
		return unavailable
	}
	seen := map[string]bool{}
	for _, name := range names {
		if !cloudLeaf(name) || seen[name] {
			return unavailable
		}
		seen[name] = true
	}
	return o.post(ctx, "remove", map[string]any{"dir": dir, "names": names}, nil)
}

// 仅验证 OpenList 能解析文件链接，不将账号凭据传给下载地址。
func (o cloudOps) readable(ctx context.Context, dir, name string, size int64) bool {
	if !cloudDirectory(dir) || !cloudLeaf(name) || size <= 0 {
		return false
	}
	var f struct {
		Name string
		Size int64
		Dir  *bool  `json:"is_dir"`
		Raw  string `json:"raw_url"`
	}
	if o.post(ctx, "get", map[string]any{"path": path.Join(dir, name)}, &f) != nil || f.Name != name || f.Size != size || f.Dir == nil || *f.Dir {
		return false
	}
	u, err := url.Parse(f.Raw)
	return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http")
}
