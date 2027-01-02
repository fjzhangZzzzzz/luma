package main

import (
	"context"
	"encoding/xml"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 仅扫描当前任务的 STRM 占位文件，数据库和输出随隔离目录回收。
const javDefaults = `config_version: 3
scrapers:
  javbus:
    enabled: true
file_matching:
  extensions: [".strm"]
  min_size_mb: 0
mediainfo:
  enabled: false
database:
  type: sqlite
  dsn: "javinizer.db"
`

// 显式启用来源，--scrapers 仅调整已启用来源的顺序。
// 内置配置只沿用无凭据的本机 HTTP 代理，其他环境请提供独立配置。
func javConfigFor(proxy string) string {
	u, e := url.Parse(proxy)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Port() == "" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") || (proxy != "http://"+u.Host && proxy != "http://"+u.Host+"/") {
		return javDefaults
	}
	return strings.Replace(javDefaults, "scrapers:\n", "scrapers:\n  proxy:\n    enabled: true\n    default_profile: main\n    profiles:\n      main:\n        url: "+strconv.Quote(proxy)+"\n", 1)
}

type javScraper struct{ bin, config string }

// 只交给刮削器一个按番号命名的占位文件，避免传递真实播放地址和凭据。
func (j javScraper) run(ctx context.Context, code string) ([]byte, error) {
	if code == "" || feedCode.FindString(code) != code || !filepath.IsLocal(code) {
		return nil, errCandidate
	}
	dir, e := os.MkdirTemp("", "luma-scrape-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "input"), filepath.Join(dir, "output")
	if os.Mkdir(in, 0700) != nil || os.Mkdir(out, 0700) != nil || os.WriteFile(filepath.Join(in, code+".strm"), []byte("https://example.invalid/video.mp4"), 0600) != nil {
		return nil, errCandidate
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	args := []string{"--config", j.config, "sort", in, "--dest", out, "--download=false", "--nfo=true"}
	if j.config == "" {
		args[1] = filepath.Join(dir, "config.yaml")
		if os.WriteFile(args[1], []byte(javConfigFor(os.Getenv("HTTPS_PROXY"))), 0600) != nil {
			return nil, errCandidate
		}
		args = append(args, "--scrapers", "r18dev,javbus")
	}
	cmd := exec.CommandContext(ctx, j.bin, args...)
	cmd.Dir = dir
	cmd.Env = []string{"JAVINIZER_DB=" + filepath.Join(dir, "javinizer.db")}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT", "TEMP", "TMP", "PATH", "LANG":
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if cmd.Run() != nil {
		return nil, errCandidate
	}
	return scrapedNFO(out, code)
}
func scrapedNFO(dir, code string) ([]byte, error) {
	var raw []byte
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil || d.Type()&os.ModeSymlink != 0 {
			return errCandidate
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".nfo") {
			return nil
		}
		if raw != nil || !d.Type().IsRegular() {
			return errCandidate
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		defer f.Close()
		raw, e = io.ReadAll(io.LimitReader(f, maxCandidateNFOBytes+1))
		if e != nil {
			return e
		}
		var m struct {
			IDs   []string "xml:\"id\""
			Title string   "xml:\"title\""
		}
		if xml.Unmarshal(raw, &m) != nil || len(m.IDs) != 1 || !strings.EqualFold(strings.TrimSpace(m.IDs[0]), code) || strings.TrimSpace(m.Title) == "" {
			return errCandidate
		}
		_, e = parseCandidateNFO(raw)
		return e
	})
	if err != nil || raw == nil {
		return nil, errCandidate
	}
	return raw, nil
}
