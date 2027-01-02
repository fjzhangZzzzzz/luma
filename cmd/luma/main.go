package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fjzhangZzzzzz/luma/scripts"
)

type item struct {
	details          metadata
	poster           http.HandlerFunc
	Name, Source, ID string
	open             http.HandlerFunc
}

//go:embed home.html
var home []byte

//go:embed subtitles.js
var subtitlesJS []byte

//go:embed recommend.js
var ranking []byte

type entry struct {
	RecommendationExcluded bool   `json:"recommendationExcluded,omitempty"`
	WorkID                 string `json:"workId,omitempty"`
	metadata
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Stream string `json:"stream"`
}

func identify(source, folder, name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(source+"\x00"+folder+"\x00"+name)))
}

func video(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\:") && strings.Contains("|.mp4|.mkv|.webm|.mov|.m4v|.avi|.ts|.rmvb|.rm|", "|"+strings.ToLower(path.Ext(name))+"|") && !strings.Contains(name, "|")
}
func local(root *os.Root, recursive bool) ([]item, error) {
	var out []item
	err := fs.WalkDir(root.FS(), ".", func(rel string, f fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if f.IsDir() {
			if rel != "." && (!recursive || strings.HasPrefix(f.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		name := f.Name()
		if !f.Type().IsRegular() || !video(name) {
			return nil
		}
		out = append(out, item{Name: name, Source: "Local", ID: identify("Local", root.Name(), rel), open: func(w http.ResponseWriter, r *http.Request) {
			file, e := root.Open(rel)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			defer file.Close()
			info, e := file.Stat()
			if e != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			http.ServeContent(w, r, name, info.ModTime(), file)
		}})
		describe(root, &out[len(out)-1], rel)
		out[len(out)-1].details.matchesImport = func(size, modified int64) bool {
			st, err := root.Lstat(rel)
			return err == nil && st.Mode().IsRegular() && st.Size() == size && st.ModTime().UnixNano() == modified
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
func server(items []item, db *sql.DB) http.Handler {
	return mediaServer(items, db, "", "", "")
}

// 公网 HTTPS 和已配对设备的处理器始终不会收到此标记。
// 只标记最终的回环界面处理器，确保重新扫描时也使用当前索引。
type insightsAdmin struct{}

func localInsights(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), insightsAdmin{}, true)))
	})
}

func mediaServer(items []item, db *sql.DB, ffmpeg, dispatchURL, dispatchKey string) http.Handler {
	mux := http.NewServeMux()
	registerTranscode(mux, items, ffmpeg)
	if db != nil {
		stateAPI(mux, db)
		registerRanking(mux, items, db)
		insights := http.NewServeMux()
		if err := registerInsights(insights, db, items); err != nil {
			panic("Cannot initialize local recommendation statistics")
		}
		mux.HandleFunc("/api/v1/insights", func(w http.ResponseWriter, r *http.Request) {
			if r.Context().Value(insightsAdmin{}) != true {
				w.WriteHeader(404)
				return
			}
			insights.ServeHTTP(w, r)
		})
		registerPlanner(mux, db)
		if err := registerDispatch(mux, db, dispatchURL, dispatchKey); err != nil {
			panic("Invalid dispatch configuration")
		}
		if err := registerQueue(mux, db); err != nil {
			panic("Cannot initialize candidate queue")
		}
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(home)
	})
	mux.HandleFunc("GET /subtitles.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Write(subtitlesJS)
	})
	mux.HandleFunc("GET /recommend.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(ranking)
	})
	catalog := make([]entry, 0, len(items))
	for i, v := range items {
		route := "/api/v1/media/" + v.ID
		if v.Source == "NFO" {
			route = ""
		}
		catalog = append(catalog, entry{WorkID: workID(v.details), metadata: v.details, ID: v.ID, Name: v.Name, Source: v.Source, Stream: route})
		if v.details.background != nil {
			mux.HandleFunc("GET "+v.details.Backdrop, v.details.background)
		}
		if v.poster != nil {
			mux.HandleFunc("GET "+v.details.Poster, v.poster)
		}
		if route == "" {
			continue
		}
		mux.HandleFunc("GET "+route, v.open)
		mux.HandleFunc(fmt.Sprintf("GET /media/%d", i), v.open)
	}
	mux.HandleFunc("GET /api/v1/library", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if dispatchURL != "" && privateReview(r) {
			w.Header().Set("X-Luma-Dispatch", "1")
		}
		if ffmpeg != "" {
			w.Header().Set("X-Luma-Compatible", "1")
			if privateReview(r) {
				w.Header().Set("X-Luma-Audio-Tracks", "1")
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		if g, ok := guestFrom(r); ok {
			selected := make([]entry, 0, len(g.IDs))
			for _, v := range catalog {
				if g.IDs[v.ID] {
					selected = append(selected, v)
				}
			}
			json.NewEncoder(w).Encode(selected)
			return
		}
		if db != nil && r.Context().Value(insightsAdmin{}) == true {
			w.Header().Set("X-Luma-Insights", "1")
		}
		w.Header().Set("X-Luma-Guest", "1")
		hidden, err := recommendationExclusions(db, items)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		result := catalog
		if len(hidden) > 0 {
			result = append([]entry(nil), catalog...)
			for i, x := range result {
				result[i].RecommendationExcluded = hidden[x.ID]
			}
		}
		json.NewEncoder(w).Encode(result)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:18096" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Forbidden", 403)
			return
		}
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if g, ok := guestFrom(r); ok && !g.permits(r.URL.Path) {
			w.WriteHeader(404)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

var unavailable = errors.New("OpenList unavailable or invalid response")
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func remote(base, dir, token string) ([]item, error) {
	return remotePage(base, dir, token, nil)
}

func remotePage(base, dir, token string, onDir func(string) error) ([]item, error) {
	return remoteListing(context.Background(), base, dir, token, onDir, false, nil)
}

func remoteListing(parent context.Context, base, dir, token string, onDir func(string) error, staging bool, seen map[string]bool, observe ...func(string, string, int64)) ([]item, error) {
	return remoteEntries(parent, base, dir, token, onDir, staging, false, seen, nil, observe...)
}
func remoteEntries(parent context.Context, base, dir, token string, onDir func(string) error, staging, refresh bool, seen map[string]bool, entry func(string, int64, bool), observe ...func(string, string, int64)) ([]item, error) {
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1")) || !strings.HasPrefix(dir, "/") || path.Clean(dir) != dir {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	var out []item
	if seen == nil {
		seen = map[string]bool{}
	}
	total := -1
	for n := 1; n <= 100; n++ {
		b, _ := json.Marshal(map[string]any{"path": dir, "page": n, "per_page": 100, "refresh": refresh && n == 1})
		req, e := http.NewRequestWithContext(ctx, "POST", base+"/api/fs/list", strings.NewReader(string(b)))
		if e != nil {
			return nil, unavailable
		}
		req.Header.Set("Authorization", token)
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		if e != nil {
			return nil, unavailable
		}
		var v struct {
			Code int
			Data *struct {
				Total   *int
				Content []struct {
					Name, Sign string
					Size       int64
					Modified   string
					Dir        bool `json:"is_dir"`
				}
			}
		}
		e = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v)
		resp.Body.Close()
		if e != nil || resp.StatusCode != 200 || v.Code != 200 || v.Data == nil || v.Data.Total == nil || n > 1 && total != *v.Data.Total {
			return nil, unavailable
		}
		total = *v.Data.Total
		for _, f := range v.Data.Content {
			if seen[f.Name] {
				return nil, unavailable
			}
			seen[f.Name] = true
			if entry != nil {
				entry(f.Name, f.Size, f.Dir)
			}
			if f.Dir && onDir != nil {
				if err := onDir(f.Name); err != nil {
					return nil, err
				}
			}
			if f.Dir || !video(f.Name) {
				continue
			}
			id := identify("OpenList", base+dir, f.Name)
			if staging {
				modified, err := time.Parse(time.RFC3339Nano, f.Modified)
				if err != nil || modified.IsZero() || f.Size <= 0 || !validSTRMPath(f.Name) || !validRemoteSegment(f.Name) {
					continue
				}
				id = identify("OpenListStaging", fmt.Sprintf("%s%s/%d/%s", base, dir, f.Size, modified.UTC().Format(time.RFC3339Nano)), f.Name)
			}
			stream := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/p" + path.Join(dir, f.Name)}
			if f.Sign != "" {
				stream.RawQuery = url.Values{"sign": {f.Sign}}.Encode()
			}
			for _, fn := range observe {
				fn(id, stream.String(), f.Size)
			}
			out = append(out, item{metadata{}, nil, f.Name, "OpenList", id, func(w http.ResponseWriter, r *http.Request) {
				q, e := http.NewRequestWithContext(r.Context(), r.Method, stream.String(), nil)
				if e != nil {
					http.Error(w, "Invalid media", 502)
					return
				}
				q.Header.Set("Accept-Encoding", "identity")
				if h := r.Header.Get("Range"); h != "" {
					q.Header.Set("Range", h)
				}
				res, e := client.Do(q)
				if e != nil {
					http.Error(w, "Stream unavailable", 502)
					return
				}
				defer res.Body.Close()
				if res.StatusCode != 200 && res.StatusCode != 206 && res.StatusCode != 416 {
					http.Error(w, "Stream unavailable", 502)
					return
				}
				for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
					if h := res.Header.Get(k); h != "" {
						w.Header().Set(k, h)
					}
				}
				typ := mime.TypeByExtension(path.Ext(f.Name))
				if !strings.HasPrefix(typ, "video/") {
					typ = "application/octet-stream"
				}
				w.Header().Set("Content-Type", typ)
				w.WriteHeader(res.StatusCode)
				io.Copy(w, res.Body)
			}})
		}
		if len(seen) == total {
			return out, nil
		}
		if len(v.Data.Content) == 0 {
			return nil, unavailable
		}
	}
	return nil, unavailable
}
func loopbackPort(host string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			w.WriteHeader(403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin != "http://"+host {
				w.WriteHeader(403)
				return
			}
			r.Header.Set("Origin", "http://127.0.0.1:18096")
		}
		r.Host = "127.0.0.1:18096"
		next.ServeHTTP(w, r)
	})
}

func scanMounted(root, origin, prefix, catalog string) ([]item, error) {
	var items []item
	for _, group := range []string{"Movies", "TV"} {
		batch, err := scanSTRM(filepath.Join(root, group), origin, prefix+group+"/")
		if err != nil || len(batch) == 0 {
			return nil, unavailable
		}
		items = append(items, batch...)
	}
	if catalog != "" && enrichCatalog(items, catalog) != nil {
		return nil, unavailable
	}
	return items, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "chart-preview" {
		if len(os.Args) != 5 || chartPreview(os.Args[2], os.Args[3], os.Args[4]) != nil {
			log.Fatal("榜单预览失败，请检查公开榜单、本机 JAVBus API 和新清单路径")
		}
		return
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "jellyfin-exporter":
			if len(os.Args) != 2 || scripts.WriteExporter() != nil {
				log.Fatal("Run luma jellyfin-exporter in a writable directory without an existing jellyfin_catalog.py")
			}
			fmt.Println("Created jellyfin_catalog.py. Run python3 jellyfin_catalog.py --help for usage.")
			return
		case "check-device-tls":
			if err := checkDeviceTLS(os.Args[2:], os.Stdout); err != nil {
				log.Fatal(err)
			}
			return
		case "backup", "restore":
			if err := runBackupCommand(os.Args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "setup", "-config":
			args, err := setupArgs(os.Args[1:], os.Stdin, os.Stdout)
			if err != nil {
				log.Fatal(err)
			}
			os.Args = append([]string{os.Args[0]}, args...)
		}
	}
	localRescan := flag.Bool("local-rescan", false, "enable loopback-only manual refresh of a dedicated local library")
	javBin := flag.String("javinizer-bin", "", "入库前执行的 Javinizer-Go 绝对路径")
	javConfig := flag.String("javinizer-config", "", "可选的独立刮削配置绝对路径，留空使用内置 STRM 配置")
	importLimit := flag.Int64("staging-import-max-bytes", 0, "opt into confirmed local copies up to this many bytes per file")
	stageBase := flag.String("staging-openlist", "", "read-only OpenList origin for loopback staging")
	stageDir := flag.String("staging-dir", "", "isolated OpenList delivery directory")
	stagePath := flag.String("staging", "", "dedicated read-only folder for loopback review of accepted deliveries")
	privateLibrary := flag.Bool("private-library", false, "dedicated loopback library with separate database and .luma-private root")
	folder := flag.String("local", "", "local media folder")
	archiveDir := flag.String("private-archive-dir", "", "只读匹配私有归档第一层的待审作品")
	privateBase := flag.String("private-openlist", "", "read-only OpenList origin for a private loopback library")
	base := flag.String("openlist", "", "OpenList origin without trailing slash")
	dir := flag.String("dir", "", "OpenList folder")
	dbPath := flag.String("db", "", "SQLite file (defaults to user config directory)")
	tv := flag.Bool("tv", false, "enable paired device API on loopback port 18097")
	nfo := flag.String("nfo", "", "standalone directory of metadata-only NFO files")
	art := flag.String("art", "", "optional artwork folder for NFO preview")
	recursive := flag.Bool("recursive", false, "include non-hidden subdirectories under -local")
	remoteRecursive := flag.Bool("openlist-recursive", false, "include nested OpenList folders")
	containerHTTP := flag.Bool("container-http", false, "listen on all container interfaces; publish only on host loopback")
	indexOnly := flag.Bool("index-only", false, "index local inputs offline and exit")
	webPort := flag.Int("web-port", 18096, "loopback web port")
	strmOrigin := flag.String("strm-origin", "", "trusted OpenList origin for signed STRM pointers")
	strmRoot := flag.String("strm-root", "", "root containing only Movies and TV mounts")
	strmPrefix := flag.String("strm-prefix", "", "trusted /d/ path ending in / before Movies and TV")
	ffmpeg := flag.String("ffmpeg", "", "absolute path to a trusted ffmpeg for optional web compatibility playback")
	catalogRoot := flag.String("catalog", "", "STRM or private OpenList metadata and artwork directory")
	coverURL := flag.String("candidate-cover-url", "", "optional trusted JPEG base URL for pending candidate codes")
	publisherCovers := flag.Bool("publisher-covers", false, "从公开发行页低频补齐本机私有封面")
	covers := flag.String("candidate-covers", "", "private local review JPEG directory")
	weeklyJav := flag.String("weekly-javinizer", "", "只为本期公开周榜按需补全资料的 Javinizer-Go 绝对路径")
	weekly := flag.String("javdb-weekly", "", "私有库只读周榜所用的 javdbapi 程序绝对路径")
	busModule := flag.String("javbus-module", "", "私有库使用的 JavBus API 编译模块绝对路径，读取公开新作和版本线索")
	masterChart := flag.String("javmaster-chart", "", "JavMaster 公开高评价缓存 javlibrary_best_rated.json 的绝对路径")
	bestRated := flag.Bool("best-rated", false, "私有库定期读取公开最高评价榜单")
	busPreview := flag.String("javbus-preview", "", "本机 JAVBus API 地址，仅用于榜单版本预览")
	charts := flag.String("listing-dir", "", "trusted folder of saved public HTML charts")
	feeds := flag.String("feeds", "", "private candidate JSON directory imported at startup")
	versionsURL := flag.String("versions-url", "", "trusted JSON version inventory subscription; alternative to -versions")
	versions := flag.String("versions", "", "local version inventory for preview only")
	endpoint := flag.String("translate-url", "", "optional chat completions endpoint")
	model := flag.String("translate-model", "", "translation model")
	candidateLimit := flag.Int("candidate-translation-hourly", 0, "maximum confirmed candidate plot translations per hour on the local UI (0 disables)")
	limit := flag.Int("translate-limit", 0, "maximum new translations on startup, default cache only")
	external := flag.Bool("allow-remote-translation", false, "permit plot text to be sent to configured HTTPS endpoint")
	secureAddr := flag.String("https-addr", "", "optional dedicated Web TLS listen address")
	secureHost := flag.String("https-host", "", "exact public HTTPS web authority")
	cert := flag.String("tls-cert", "", "TLS certificate chain path")
	keyFile := flag.String("tls-key", "", "TLS private key path")
	candidateNFO := flag.String("candidate-nfo", "", "optional trusted local metadata directory for pending candidates")
	publicHints := flag.Bool("public-version-hints", false, "仅私有库从本轮公开发行页抽样核对索引线索")
	publisherLimit := flag.Int("publisher-details", 0, "每轮最多补充的发行方公开详情数（0–4，默认关闭）")
	var listing, xmlFeed, feedURL discoverySources
	flag.Var(&listing, "discover-listing", "可信 HTML 榜单地址，可重复指定")
	flag.Var(&xmlFeed, "discover-xml", "可信 RSS 2.0 或 Atom 地址，可重复指定")
	flag.Var(&feedURL, "discover-url", "可信 JSON 候选订阅地址，可重复指定")
	every := flag.Duration("discover-every", 0, "poll period (minimum 15m), default once at startup")
	cloudRescan := flag.Duration("private-rescan", 0, "refresh a private OpenList library periodically (minimum 5m)")
	rescan := flag.Duration("strm-rescan", 0, "refresh a dedicated STRM library periodically (minimum 5m)")
	plainDeviceAddr := flag.String("device-http", "", "development only: unencrypted household device listener on RFC1918 IPv4:port")
	mobileAddr := flag.String("device-https", "", "optional private device TLS listener IP:port")
	allowedDevices := flag.String("device-allow", "", "comma-separated permitted device IPs")
	mobileCert := flag.String("device-cert", "", "device TLS server certificate")
	mobileKey := flag.String("device-key", "", "device TLS server private key")
	offlinePreview := flag.String("offline-preview", "", "read a versioned offline manifest without registering a receiver")
	organizeBase := flag.String("organize-openlist", "", "私有云端整理接口")
	organizeStage := flag.String("organize-stage", "", "整理账号内的暂存根目录")
	organizeDest := flag.String("organize-dest", "", "整理账号内的正式根目录")
	weeklyDownload := flag.Bool("weekly-download", false, "允许私有周榜逐项确认下载")
	offlineFile := flag.String("offline-manifest", "", "private allowlist for explicitly confirmed OpenList 115 Open tasks")
	dailyTasks := flag.Int64("offline-daily-tasks", 0, "本库每天最多提交的 115 任务数")
	dailyBytes := flag.Int64("offline-daily-bytes", 0, "本库每天最多提交的 115 视频声明字节数")
	parallel := flag.Int64("offline-parallel", 0, "本库最多同时等待交付核对的 115 任务数")
	offlineLimit := flag.Int64("offline-max-tasks", 0, "maximum entries in the offline allowlist")
	receiverFile := flag.String("receiver-manifest", "", "private allowlist of verified downloads for loopback review")
	receiverBudget := flag.Int64("receiver-max-bytes", 0, "total allowed bytes across the receiver manifest")
	dispatchURL := flag.String("dispatch-url", "", "optional approved-plan webhook with explicit second confirmation")
	homeTranslations := flag.Int("home-translations", 0, "每轮最多自动翻译 N 条符合条件的私有首页简介（0–12）")
	homeAdvisor := flag.Bool("home-advisor", false, "automatically rank private home recommendations with the configured advisor")
	advisorExcerpts := flag.Bool("advisor-excerpts", false, "use up to 100 synopsis characters for code-only candidates")
	advisorURL := flag.String("advisor-url", "", "optional candidate advisor chat completions endpoint")
	advisorModel := flag.String("advisor-model", "", "candidate advisor model")
	remoteAdvisor := flag.Bool("allow-remote-advisor", false, "allow sending pending candidate metadata to an HTTPS advisor")
	relinkList := flag.Bool("relink-list", false, "print active and missing media IDs with names after offline indexing")
	relinkFrom := flag.String("relink-from", "", "missing media ID to inspect for owner state transfer")
	relinkTo := flag.String("relink-to", "", "active replacement media ID")
	relinkApply := flag.Bool("relink-apply", false, "commit the inspected owner state transfer")
	var rules ratingRules
	flag.Var(&rules, "rating-rule", "allow 720p for new feed ratings meeting SOURCE:SCORE:VOTES (repeat per source)")
	flag.Parse()
	if *masterChart != "" {
		if *bestRated || !filepath.IsAbs(*masterChart) || filepath.Base(*masterChart) != "javlibrary_best_rated.json" {
			log.Fatal("请选择一个高评榜来源，并指定 JavMaster 公开高评价缓存")
		}
		*bestRated = true
	}
	var privateTLS *tls.Config
	var privateSource *previewSource
	if *privateBase != "" {
		privateSource = &previewSource{base: *privateBase, dir: *dir, token: os.Getenv("LUMA_PRIVATE_OPENLIST_TOKEN")}
		if !*privateLibrary || *base != "" || !privateSource.valid(*stageBase, *stageDir) || *indexOnly || *limit != 0 {
			log.Fatal("Private OpenList requires private mode, a dedicated read-only directory, and no startup translations")
		}
	}
	var archiveSource *previewSource
	if *archiveDir != "" {
		if privateSource == nil {
			log.Fatal("归档需要私有 OpenList 媒体库")
		}
		archiveSource = &previewSource{base: privateSource.base, dir: *archiveDir, token: privateSource.token}
		if !archiveSource.valid(*privateBase, *dir) || !archiveSource.valid(*stageBase, *stageDir) {
			log.Fatal("归档目录必须与正式库及暂存目录分开")
		}
	}
	if *privateLibrary && !*indexOnly {
		identity, err := tls.LoadX509KeyPair(*cert, *keyFile)
		if err != nil {
			log.Fatal("Private mode requires a TLS certificate and key")
		}
		if _, err = authenticatedWeb(http.NotFoundHandler(), "127.0.0.1", os.Getenv("LUMA_PRIVATE_PASSWORD")); err != nil {
			log.Fatal("Private mode requires a strong LUMA_PRIVATE_PASSWORD")
		}
		privateTLS = &tls.Config{Certificates: []tls.Certificate{identity}, MinVersion: tls.VersionTLS12}
	}
	if *privateLibrary {
		if !validPrivateRoot(*folder, *dbPath) || *tv || *containerHTTP || *secureAddr != "" || *secureHost != "" || *base != "" || *strmRoot != "" || *nfo != "" || *webPort == 18096 {
			log.Fatal("Private mode requires a dedicated absolute .luma-private folder, absolute database, separate web port and no sharing")
		}
	} else {
		for _, dir := range []string{*folder, *strmRoot, *nfo, *art, *catalogRoot} {
			if dir != "" {
				if reserved, err := privatePath(dir); err != nil || reserved {
					log.Fatal("Cannot use this directory in a family library")
				}
			}
		}
	}
	if *candidateNFO != "" {
		if *containerHTTP || *indexOnly {
			log.Fatal("Candidate metadata requires loopback administration")
		}
		root, err := openStaging(*candidateNFO, *folder, *strmRoot, *nfo, *art, *catalogRoot, *stagePath)
		if err != nil {
			log.Fatal("Candidate metadata requires a separate local directory")
		}
		*candidateNFO = root.Name()
		root.Close()
	}
	var coverRoot *os.Root
	if *coverURL != "" && (!validDiscoveryURL(*coverURL) || *containerHTTP || *indexOnly) {
		log.Fatal("Invalid private candidate cover source")
	}
	if *covers != "" {
		if *containerHTTP || *indexOnly {
			log.Fatal("Candidate covers require loopback administration")
		}
		root, err := openStaging(*covers, *folder, *strmRoot, *nfo, *art, *catalogRoot, *stagePath)
		if err != nil {
			log.Fatal("Candidate covers require a separate private directory")
		}
		defer root.Close()
		coverRoot = root
	}
	if *cloudRescan != 0 {
		if privateSource == nil || *cloudRescan < 5*time.Minute || *rescan != 0 {
			log.Fatal("Private rescan requires private OpenList and an interval of at least five minutes")
		}
		*localRescan = true
	}
	if *importLimit < 0 || (*importLimit > 0 && (!*localRescan || (*stagePath == "" && *stageBase == ""))) {
		log.Fatal("Staged import requires staging and local rescan")
	}
	var previews *previewSource
	if *stageBase != "" || *stageDir != "" {
		previews = &previewSource{base: *stageBase, dir: *stageDir, token: os.Getenv("LUMA_STAGING_TOKEN")}
		if *stagePath != "" || *indexOnly || *containerHTTP || !previews.valid(*base, *dir) {
			log.Fatal("Invalid OpenList staging settings")
		}
	}
	var stage *os.Root
	if *stagePath != "" {
		if *containerHTTP || *indexOnly {
			log.Fatal("Staging requires loopback administration")
		}
		var err error
		stage, err = openStaging(*stagePath, *folder, *strmRoot, *nfo, *art)
		if err != nil {
			log.Fatal("Staging requires a separate directory outside library roots")
		}
		defer stage.Close()
		previews = &previewSource{root: stage}
	}
	if *javBin != "" || *javConfig != "" {
		if *importLimit <= 0 || !filepath.IsAbs(*javBin) || (*javConfig != "" && !filepath.IsAbs(*javConfig)) {
			log.Fatal("刮削需要启用暂存入库并指定程序绝对路径，自定义配置也须为绝对路径")
		}
		previews.scraper = &javScraper{*javBin, *javConfig}
	}
	var downloads *receiver
	if *receiverFile != "" || *receiverBudget != 0 {
		if stage == nil || *dispatchURL != "" {
			log.Fatal("Verified receiver requires local staging without a webhook")
		}
		var err error
		downloads, err = newReceiver(*receiverFile, stage, *receiverBudget)
		if err != nil {
			log.Fatal("Invalid verified download manifest or budget")
		}
	}
	budget := offlineBudget{*dailyTasks, *dailyBytes, *parallel}
	if !budget.valid() {
		log.Fatal("115 实际额度需同时设置正数任务数、总字节和并发数")
	}
	if *weeklyDownload || *offlineFile != "" || *offlineLimit != 0 || budget.tasks != 0 {
		if previews == nil || previews.root != nil || downloads != nil || *dispatchURL != "" {
			log.Fatal("Offline tasks require dedicated OpenList staging without another receiver")
		}
		var err error
		if *weeklyDownload {
			if !*privateLibrary || *weekly == "" || *busModule == "" || !*publicHints || budget.tasks <= 0 || *offlineFile != "" || *offlineLimit != 0 || *versions != "" || *versionsURL != "" || (*importLimit > 0 && previews.scraper == nil) {
				log.Fatal("周榜下载需要独立暂存区、完整额度和双源核对")
			}
			downloads, err = offlineCloud(previews, os.Getenv("LUMA_OFFLINE_TOKEN"), 1)
		} else {
			downloads, err = newOfflineReceiver(*offlineFile, previews, os.Getenv("LUMA_OFFLINE_TOKEN"), *offlineLimit)
		}
		if err != nil {
			log.Fatal("Invalid offline allowlist, credentials or task budget")
		}
		downloads.budget = budget
		if *importLimit > 0 {
			previews.completed = downloads.completed
		}
	}
	var organizer *cloudOrganizer
	if *organizeBase != "" || *organizeStage != "" || *organizeDest != "" {
		ops := cloudOps{*organizeBase, os.Getenv("LUMA_ORGANIZE_TOKEN")}
		cleaner := cloudOps{*organizeBase, os.Getenv("LUMA_CLEANUP_TOKEN")}
		if !*weeklyDownload || !*localRescan || privateSource == nil || *weeklyJav == "" || *catalogRoot == "" || !ops.valid() || !cloudDirectory(*organizeStage) || !cloudDirectory(*organizeDest) || !validSTRMPath(*organizeStage) || !validSTRMPath(*organizeDest) || !strings.HasSuffix(*dir, *organizeDest) || !strings.HasSuffix(*organizeStage, *stageDir) || strings.HasPrefix(strings.ToLower(*organizeStage)+"/", strings.ToLower(*organizeDest)+"/") || strings.HasPrefix(strings.ToLower(*organizeDest)+"/", strings.ToLower(*organizeStage)+"/") || ops.token == downloads.writeToken || ops.token == previews.token || ops.token == privateSource.token || cleaner.token != "" && (!cleaner.valid() || cleaner.token == ops.token || cleaner.token == downloads.writeToken || cleaner.token == previews.token || cleaner.token == privateSource.token) {
			log.Fatal("整理需要独立身份、私有目录、刮削器与周榜下载")
		}
		root, e := os.OpenRoot(*catalogRoot)
		if e != nil {
			log.Fatal("无法打开私有元数据目录")
		}
		defer root.Close()
		organizer = &cloudOrganizer{library: privateSource, ops: ops, cleaner: cleaner, stage: *organizeStage, dest: *organizeDest, receiver: downloads, metadata: root, scrape: javScraper{bin: *weeklyJav}.run}
	}
	relinking := *relinkList || *relinkFrom != "" || *relinkTo != "" || *relinkApply
	if relinking {
		info, err := os.Lstat(*dbPath)
		if !*indexOnly || err != nil || !info.Mode().IsRegular() || info.Size() == 0 || *feeds != "" || *versions != "" || (*folder == "" && *strmRoot == "") || flag.NArg() != 0 {
			log.Fatal("Relinking requires -index-only, an existing -db and a complete local or STRM scan without candidate imports")
		}
		if *relinkList && (*relinkFrom != "" || *relinkTo != "" || *relinkApply) || !*relinkList && (*relinkFrom == "" || *relinkTo == "") {
			log.Fatal("Use -relink-list or both media IDs")
		}
	}
	if *indexOnly && (*base != "" || *versionsURL != "" || len(feedURL) != 0 || len(listing) != 0 || len(xmlFeed) != 0 || *endpoint != "" || *dispatchURL != "" || *advisorURL != "") {
		log.Fatal("Offline indexing excludes network providers. Use local media, NFO or mounted STRM only.")
	}
	dispatchKey := ""
	if *dispatchURL != "" {
		dispatchKey = os.Getenv("LUMA_DISPATCH_KEY")
	}
	mobileEnabled := *plainDeviceAddr != "" || *mobileAddr != "" || *allowedDevices != "" || *mobileCert != "" || *mobileKey != ""
	if mobileEnabled && (*privateLibrary || !*tv || *indexOnly || *containerHTTP) {
		log.Fatal("Use -tv for household devices without container or index-only mode")
	}
	if *localRescan && (*folder == "" || *base != "" || *strmRoot != "" || *indexOnly || *containerHTTP || *nfo != "") {
		log.Fatal("Local refresh requires a dedicated local library and loopback administration")
	}
	if *rescan != 0 && (*strmRoot == "" || *folder != "" || *base != "" || *indexOnly || *rescan < 5*time.Minute) {
		log.Fatal("Invalid STRM refresh interval or sources")
	}
	if *versionsURL != "" && (*versions != "" || !validDiscoveryURL(*versionsURL)) {
		log.Fatal("Use one valid version inventory source")
	}
	if *publicHints && (!*privateLibrary || !slices.ContainsFunc(listing, isPublisher)) {
		log.Fatal("公开索引线索需要独立私有库和已知发行页")
	}
	if *publisherLimit < 0 || *publisherLimit > 4 || (*publisherLimit > 0 && (!*privateLibrary || !slices.ContainsFunc(listing, isPublisher))) {
		log.Fatal("发行方详情补全需配置私有库和发行页，每轮最多四条")
	}
	for _, endpoint := range listing {
		if isPublisher(endpoint) && !*privateLibrary {
			log.Fatal("该发行页仅支持独立私有库")
		}
	}
	if !listing.valid() || !xmlFeed.valid() || !feedURL.valid() {
		log.Fatal("发现来源地址无效，请核对订阅配置")
	}
	if *every != 0 && ((*weekly == "" && *busModule == "" && !*bestRated && *charts == "" && *candidateNFO == "" && len(listing) == 0 && len(xmlFeed) == 0 && len(feedURL) == 0 && *versionsURL == "" && *feeds == "" && *versions == "") || *every < 15*time.Minute || *indexOnly) {
		log.Fatal("Invalid subscription interval")
	}
	if *homeTranslations < 0 || *homeTranslations > 12 || (*homeTranslations > 0 && (!*privateLibrary || !*homeAdvisor || *advisorURL == "" || *candidateLimit == 0)) {
		log.Fatal("Home translations require private home advisor and candidate translation quota")
	}
	if *candidateLimit < 0 || *candidateLimit > 60 || (*candidateLimit > 0 && (*endpoint == "" || *containerHTTP)) {
		log.Fatal("Candidate translation requires a local review UI, translation provider and hourly limit of 1 to 60")
	}
	if *endpoint != "" {
		target, err := translationURL(*endpoint)
		if err != nil || *limit < 0 || *model == "" || ((*limit > 0 || *candidateLimit > 0) && strings.HasPrefix(target, "https:") && !*external) {
			log.Fatal("Invalid translation configuration or missing HTTPS consent")
		}
	}
	if *ffmpeg != "" {
		st, err := os.Stat(*ffmpeg)
		if !filepath.IsAbs(*ffmpeg) || err != nil || !st.Mode().IsRegular() {
			log.Fatal("Invalid FFmpeg executable")
		}
	}
	if *webPort < 1024 || *webPort > 65535 || *webPort == 18097 {
		log.Fatal("Invalid web port")
	}
	if *remoteRecursive && *base == "" && privateSource == nil {
		log.Fatal("-openlist-recursive requires -openlist or -private-openlist")
	}
	if *recursive && *folder == "" {
		log.Fatal("-recursive requires -local")
	}
	if *art != "" && *nfo == "" {
		log.Fatal("-art requires -nfo")
	}
	var items []item
	if *strmRoot != "" || *strmOrigin != "" || *strmPrefix != "" {
		if *strmRoot == "" || *strmOrigin == "" || !strings.HasSuffix(*strmPrefix, "/") || *nfo != "" {
			log.Fatal("Provide STRM root, origin and prefix without -nfo")
		}
		for _, group := range []string{"Movies", "TV"} {
			more, err := scanSTRM(filepath.Join(*strmRoot, group), *strmOrigin, *strmPrefix+group+"/")
			if err != nil {
				log.Fatal("Invalid STRM library: ", group)
			}
			items = append(items, more...)
		}
	}
	if *nfo != "" {
		if *tv || *folder != "" || *base != "" {
			log.Fatal("Use -nfo alone without playback sources or device access")
		}
		abs, e := filepath.Abs(*nfo)
		if e != nil {
			log.Fatal("Invalid NFO directory")
		}
		root, e := os.OpenRoot(abs)
		if e != nil {
			log.Fatal("Cannot open NFO directory")
		}
		defer root.Close()
		items, e = preview(root)
		if e != nil {
			log.Fatal("Cannot index NFO directory")
		}
		if *art != "" {
			images, e := os.OpenRoot(*art)
			if e != nil {
				log.Fatal("Cannot open artwork directory")
			}
			defer images.Close()
			attachArtwork(images, items)
		}
		if *dbPath == "" {
			*dbPath = ":memory:"
		}
	}
	var localRoot *os.Root
	if *folder != "" {
		abs, e := filepath.Abs(*folder)
		if e != nil {
			log.Fatal("Invalid media folder")
		}
		root, e := os.OpenRoot(abs)
		if e != nil {
			log.Fatal("Cannot open media folder")
		}
		defer root.Close()
		localRoot = root
		more, e := local(root, *recursive)
		items = append(items, more...)
		if e != nil {
			log.Fatal("Cannot list folder")
		}
	}
	if privateSource != nil {
		more, e := privateSource.libraryItems(*remoteRecursive)
		if e != nil {
			log.Fatal("Private cloud directory unavailable")
		}
		items = append(items, more...)
	}
	if *base != "" {
		list := remote
		if *remoteRecursive {
			list = remoteTree
		}
		more, e := list(*base, *dir, os.Getenv("LUMA_OPENLIST_TOKEN"))
		if e != nil {
			log.Fatal(e)
		}
		items = append(items, more...)
	}
	if *strmRoot == "" && *nfo == "" && *folder == "" && *base == "" {
		flag.Usage()
		return
	}
	if privateSource != nil && privateCloudCatalog(items, *catalogRoot) != nil {
		log.Fatal("Invalid private cloud catalog")
	}
	if *catalogRoot != "" && privateSource == nil && (*strmRoot == "" || enrichCatalog(items, *catalogRoot) != nil) {
		log.Fatal("Invalid private STRM catalog")
	}
	if *dbPath == "" {
		cfg, e := os.UserConfigDir()
		if e != nil {
			log.Fatal("Set -db explicitly")
		}
		dir := filepath.Join(cfg, "Luma")
		if os.MkdirAll(dir, 0700) != nil {
			log.Fatal("Cannot create app directory")
		}
		*dbPath = filepath.Join(dir, "library.sqlite")
	}
	db, e := openScopedStore(*dbPath, items, *privateLibrary)
	if e != nil {
		log.Fatal("Cannot initialize library database")
	}
	defer db.Close()
	if relinking {
		if *relinkList {
			if listRelinkIDs(db, os.Stdout) != nil {
				log.Fatal("Cannot list media identities")
			}
		} else {
			if err := relinkOwner(db, *relinkFrom, *relinkTo, *relinkApply); err != nil {
				if errors.Is(err, errRelinkGuest) {
					log.Fatal("Revoke affected guest sessions before relinking")
				}
				log.Fatal("Cannot transfer state. Verify source, work identity and destination history")
			}
			if *relinkApply {
				fmt.Println("Owner transfer committed")
			} else {
				fmt.Println("Eligible for transfer. No owner state moved. Review both IDs before adding -relink-apply")
			}
		}
		return
	}
	if *feeds != "" && importFeeds(db, *feeds, rules...) != nil {
		log.Fatal("Invalid candidate feed")
	}
	if *weeklyJav != "" && (*weekly == "" || !filepath.IsAbs(*weeklyJav)) {
		log.Fatal("周榜刮削需要启用周榜并指定绝对路径")
	}
	if *weekly != "" && (!*privateLibrary || *indexOnly || *containerHTTP || !filepath.IsAbs(*weekly)) {
		log.Fatal("周榜只允许私有库通过可信程序读取")
	}
	if *busModule != "" && (!*privateLibrary || *indexOnly || *containerHTTP || *busPreview != "" || !filepath.IsAbs(*busModule) || filepath.Base(*busModule) != "javbus-parser.js") {
		log.Fatal("公开版本模块仅支持私有库、受信任绝对路径，与本机 API 二选一")
	}
	if *bestRated && (!*privateLibrary || *containerHTTP || *indexOnly) {
		log.Fatal("最高评价榜单仅支持私有库")
	}
	if *busPreview != "" && (!*bestRated || !localBus(*busPreview) || downloads != nil || *dispatchURL != "" || *versions != "" || *versionsURL != "" || *offlinePreview != "") {
		log.Fatal("榜单版本预览需要本机接口和独立只读清单")
	}
	if *offlinePreview != "" {
		if downloads != nil || *dispatchURL != "" || *versions != "" || *versionsURL != "" || *containerHTTP || *indexOnly || previewOfflineInventory(db, *offlinePreview) != nil {
			log.Fatal("Offline preview requires a valid versioned manifest and no other inventory or dispatch endpoint")
		}
	}
	if downloads != nil && len(downloads.versions) > 0 {
		if *versions != "" || *versionsURL != "" || receiverVersions(db, downloads) != nil {
			log.Fatal("Use a single valid version inventory")
		}
	}
	if *versions != "" && importVersions(db, *versions) != nil {
		log.Fatal("Invalid version inventory")
	}
	if translateCatalog(context.Background(), db, items, *endpoint, *model, os.Getenv("LUMA_TRANSLATE_KEY"), *limit) != nil {
		log.Print("Translation incomplete; keeping original plot where needed")
	}
	if archiveSource != nil {
		items, e = archiveSource.withArchive(db, items)
		if e != nil || indexScopedLibrary(db, items, true) != nil {
			log.Fatal("归档匹配失败")
		}
	}
	if *privateLibrary && privateImportDetails(db, items, *endpoint, *model, coverRoot) != nil {
		log.Fatal("Cannot load private import details")
	}
	if *publisherCovers && (!*privateLibrary || coverRoot == nil || len(listing) == 0) {
		log.Fatal("发行页封面需要私有库、封面目录和发行页")
	}
	var artwork publisherArtwork
	var discovery *discoveryMonitor
	var nextChart, nextBus time.Time
	if *weekly != "" || *busModule != "" || *bestRated || *charts != "" || *candidateNFO != "" || len(listing) != 0 || len(xmlFeed) != 0 || len(feedURL) != 0 || *versionsURL != "" || *feeds != "" || *versions != "" {
		var nextHints time.Time
		if *publicHints {
			var latest int64
			if restorePublicSamples(db) != nil || db.QueryRow("SELECT coalesce(max(checked),0) FROM public_samples").Scan(&latest) != nil {
				log.Fatal("无法恢复公开索引标注")
			}
			nextHints = time.Unix(latest, 0).Add(12 * time.Hour)
		}
		discovery = &discoveryMonitor{interval: *every, run: func(reload bool) []string {
			failed := []string{}
			if reload && *versions != "" && refreshLocalVersions(db, *versions) != nil {
				failed = append(failed, "localVersions")
			}
			if reload && *feeds != "" && importFeeds(db, *feeds, rules...) != nil {
				failed = append(failed, "localFeed")
			}
			if *versionsURL != "" {
				if err := refreshVersions(context.Background(), db, *versionsURL); err != nil {
					failed = append(failed, discoveryFailure("versions", err))
				}
			}
			failed = append(failed, feedURL.refresh("feed", func(endpoint string) error { return discover(context.Background(), db, endpoint, rules...) })...)
			if *charts != "" && importCharts(db, *charts) != nil {
				failed = append(failed, "localCharts")
			}
			var codes []string
			if (*busModule != "" || *weekly != "") && !time.Now().Before(nextBus) {
				nextBus = time.Now().Add(12 * time.Hour)
				var top string
				if *weekly != "" {
					var e error
					top, e = refreshWeekly(context.Background(), db, *weekly, *busModule != "", *weeklyJav != "")
					if e != nil {
						failed = append(failed, discoveryFailure("javdb", e))
					}
				}
				if *busModule != "" {
					if err := refreshBusModule(context.Background(), db, *busModule, top, *publicHints); err != nil {
						failed = append(failed, discoveryFailure("javbus", err))
					}
				}
			}
			if *bestRated && !time.Now().Before(nextChart) {
				nextChart = time.Now().Add(12 * time.Hour)
				if err := refreshChart(context.Background(), db, *busPreview, *masterChart); err != nil {
					failed = append(failed, discoveryFailure("bestRated", err))
				}
			}
			var groups [][]string
			var collect func([]feedCandidate)
			if *publicHints && !time.Now().Before(nextHints) {
				checked, err := publicChecks(db)
				if err != nil {
					failed = append(failed, "publicHints")
				} else {
					collect = func(cards []feedCandidate) {
						if len(groups) >= 3 {
							return
						}
						start := len(codes)
						for len(codes)-start < 6 {
							code := pickSample(cards, checked, codes)
							if code == "" {
								break
							}
							codes = append(codes, code)
						}
						if len(codes) > start {
							groups = append(groups, codes[start:])
						}
					}
				}
			}
			var art map[string]string
			if *publisherCovers {
				art = map[string]string{}
			}
			failed = append(failed, listing.refresh("listing", func(endpoint string) error {
				return discoverListingDetails(context.Background(), db, endpoint, publisherQuota(listing, endpoint, *publisherLimit), collect, art)
			})...)
			if len(art) > 0 {
				artwork.start(db, coverRoot, art)
			}
			if len(codes) > 0 {
				nextHints = time.Now().Add(12 * time.Hour)

				if err := refreshPublicHints(context.Background(), db, groups); err != nil {
					failed = append(failed, discoveryFailure("publicHints", err))
				}
			}
			failed = append(failed, xmlFeed.refresh("syndication", func(endpoint string) error { return discoverSyndication(context.Background(), db, endpoint, rules...) })...)
			if *candidateNFO != "" && importCandidateNFO(db, *candidateNFO, rules...) != nil {
				failed = append(failed, "candidateNFO")
			}
			if len(failed) > 0 {
				log.Printf("Discovery refresh incomplete: %v", failed)
			}
			return failed
		}}
		if len(listing) == 1 && isPublisher(listing[0]) {
			discovery.retryListing = func() error {
				return discoverListingDetails(context.Background(), db, listing[0], *publisherLimit, nil, nil)
			}
		}
		discovery.poll(false, false)
		if *every > 0 {
			go func() {
				ticker := time.NewTicker(*every)
				defer ticker.Stop()
				for range ticker.C {
					discovery.poll(true, false)
				}
			}()
		}
	}
	if *indexOnly {
		return
	}
	handler := mediaServer(items, db, *ffmpeg, *dispatchURL, dispatchKey)
	var refresh func() bool
	scanInterval := max(*rescan, *cloudRescan)
	if scanInterval > 0 || *localRescan {
		var live atomic.Pointer[http.Handler]
		// 初始接口与下方的包装器保持分离。
		initial := handler
		live.Store(&initial)
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*live.Load()).ServeHTTP(w, r) })
		var scanMu sync.Mutex
		refresh = func() bool {
			scanMu.Lock()
			defer scanMu.Unlock()
			var next []item
			var err error
			if *localRescan {
				next, err = local(localRoot, *recursive)
				if err == nil && privateSource != nil {
					more, e := privateSource.libraryItems(*remoteRecursive)
					if e != nil || len(more) == 0 {
						return false
					}
					next = append(next, more...)
				}
			} else {
				next, err = scanMounted(*strmRoot, *strmOrigin, *strmPrefix, *catalogRoot)
			}
			if err != nil || len(next) == 0 {
				return false
			}
			if privateSource != nil && privateCloudCatalog(next, *catalogRoot) != nil {
				return false
			}
			if translateCatalog(context.Background(), db, next, *endpoint, *model, "", 0) != nil {
				log.Print("Translation cache unavailable")
			}
			next, err = archiveSource.withArchive(db, next)
			if err != nil {
				return false
			}
			if *privateLibrary && privateImportDetails(db, next, *endpoint, *model, coverRoot) != nil {
				return false
			}
			candidate := mediaServer(next, db, *ffmpeg, *dispatchURL, dispatchKey)
			if indexScopedLibrary(db, next, *privateLibrary) != nil {
				return false
			}
			live.Store(&candidate)
			return true
		}
		if scanInterval > 0 {
			go func() {
				ticker := time.NewTicker(scanInterval)
				defer ticker.Stop()
				for range ticker.C {
					if !refresh() {
						log.Print("Library scan incomplete; previous library retained")
					}
				}
			}()
		}
	}
	if !*privateLibrary && (*secureAddr != "" || *secureHost != "" || *cert != "" || *keyFile != "") {
		protected, err := authenticatedWeb(handler, *secureHost, os.Getenv("LUMA_WEB_PASSWORD"))
		if err != nil || *secureAddr == "" || *cert == "" || *keyFile == "" || *containerHTTP {
			log.Fatal("Invalid HTTPS options")
		}
		secure := http.Server{Addr: *secureAddr, Handler: protected, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
		go func() {
			if err := secure.ListenAndServeTLS(*cert, *keyFile); err != nil {
				log.Fatal("Cannot start HTTPS listener")
			}
		}()
	}
	if *tv {
		pair, err := loadPairing(db)
		if err != nil {
			log.Fatal("Cannot load paired device")
		}
		devices := http.Server{Addr: "127.0.0.1:18097", Handler: pair.device(handler), ReadHeaderTimeout: 5 * time.Second}
		if mobileEnabled {
			mobile, err := deviceServer(devices.Handler, *mobileAddr, *plainDeviceAddr, *allowedDevices, *mobileCert, *mobileKey)
			if err != nil {
				log.Fatal("Invalid device listener configuration")
			}
			handler = deviceSetup(handler, mobile)
			listener, err := net.Listen("tcp", mobile.Addr)
			if err != nil {
				log.Fatal("Cannot bind device listener")
			}
			go func() {
				if mobile.TLSConfig == nil {
					log.Print("Development device HTTP enabled. Pairing, credentials and media are unencrypted.")
					log.Fatal(mobile.Serve(listener))
				}
				if mobile.ServeTLS(listener, "", "") != nil {
					log.Fatal("Device TLS listener stopped")
				}
			}()
		}
		go func() { log.Fatal(devices.ListenAndServe()) }()
		handler = pair.web(handler)
	}
	if *advisorURL != "" {
		if *containerHTTP {
			log.Fatal("Candidate advisor requires loopback administration")
		}
		localMux := http.NewServeMux()
		if err := registerAdvisor(localMux, db, *advisorURL, *advisorModel, os.Getenv("LUMA_ADVISOR_KEY"), *remoteAdvisor, *advisorExcerpts); err != nil {
			log.Fatal("Invalid candidate advisor settings")
		}
		next := handler
		localMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/library" {
				w.Header().Set("X-Luma-Advisor", "1")
				if *privateLibrary && *homeAdvisor {
					w.Header().Set("X-Luma-Home-Advisor", "1")
					w.Header().Set("X-Luma-Home-Translations", fmt.Sprint(*homeTranslations))
				}
			}
			next.ServeHTTP(w, r)
		})
		handler = localMux
	}
	if !*containerHTTP {
		handler = candidateDetails(db, handler, *endpoint, *model, os.Getenv("LUMA_TRANSLATE_KEY"), *candidateLimit)
		if coverRoot != nil || *coverURL != "" {
			handler = candidateCovers(db, coverRoot, *coverURL, handler)
		}
		if previews != nil {
			local := http.NewServeMux()
			registerDispatchHistory(local, db, *dispatchURL != "", previews)
			if *ffmpeg != "" {
				registerStagedFacts(local, db, previews, *ffmpeg)
			}
			local.Handle("/", handler)
			handler = local
			if downloads != nil {
				if !persistentDispatchDB(db) {
					log.Fatal("Receiver requires a persistent database")
				}
				if err := downloads.recoverPublished(db); err != nil {
					log.Fatal("Cannot reconcile verified deliveries")
				}
				handler = downloads.wrap(handler, db)
			}
		}
		if discovery != nil {
			handler = discovery.wrap(handler)
		}
		if *weekly != "" && (*busModule != "" || *weeklyJav != "") {
			var scrape weeklyScrape
			if *weeklyJav != "" {
				scrape = javScraper{bin: *weeklyJav}.run
			}
			var weeklyReceiver *receiver
			if *weeklyDownload {
				weeklyReceiver = downloads
			}
			handler = weeklyVersions(handler, db, *busModule, *publicHints, scrape, weeklyReceiver)
		}
		if organizer != nil {
			organizer.db = db
			organizer.refresh = refresh
			handler = organizer.wrap(handler)
		}
		handler = localInsights(handler)
		if *localRescan {
			handler = localRefresh(handler, refresh)
			if *importLimit > 0 {
				handler = stagingImport(handler, db, previews, localRoot, *importLimit, refresh)
			}
		}
	}
	addr := fmt.Sprintf("127.0.0.1:%d", *webPort)
	if *privateLibrary {
		protected, err := privateWeb(handler, addr, os.Getenv("LUMA_PRIVATE_PASSWORD"))
		if err != nil || privateTLS == nil {
			log.Fatal("Private mode requires TLS certificate, key and a strong LUMA_PRIVATE_PASSWORD")
		}
		s := http.Server{Addr: addr, TLSConfig: privateTLS, Handler: protected, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
		log.Print("https://" + addr)
		if s.ListenAndServeTLS("", "") != nil {
			log.Fatal("Cannot serve private library")
		}
		return
	}
	log.Print("http://" + addr)
	if *webPort != 18096 {
		handler = loopbackPort(addr, handler)
	}
	if *containerHTTP {
		addr = fmt.Sprintf("0.0.0.0:%d", *webPort)
	}
	s := http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(s.ListenAndServe())
}
