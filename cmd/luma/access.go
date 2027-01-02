package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const webSessionCookie = "__Host-luma"
const webSessionTTL = 12 * time.Hour
const loginPage = `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>登录 Luma</title><style>body{background:#101114;color:#eee;font:16px system-ui;display:grid;place-items:center;min-height:90vh}form{max-width:20rem;width:85%}input,button{font:inherit;display:block;width:100%;padding:.8rem;border:0;border-radius:.4rem;box-sizing:border-box;margin:.6rem 0 1.2rem}input{color:white;background:#282b30}button{background:#00a4dc;color:white;cursor:pointer}</style>
<form method="post" action="/login"><h1>Luma</h1><label>访问密码<input type="password" name="password" autocomplete="current-password" required maxlength="512"></label><button>登录</button></form></html>`

type webGrant struct {
	expires time.Time
	ctx     context.Context
	cancel  context.CancelFunc
}

func (a *webAccess) revoke(key [32]byte) {
	if grant, ok := a.sessions[key]; ok {
		grant.cancel()
		delete(a.sessions, key)
	}
}

type webAccess struct {
	private  bool
	cookie   string
	next     http.Handler
	host     string
	secret   [32]byte
	now      func() time.Time
	mu       sync.Mutex
	sessions map[[32]byte]webGrant
	failures []loginFailure
}
type loginFailure struct {
	ip string
	at time.Time
}

func validWebHost(host string) bool {
	u, e := url.Parse("https://" + host)
	if e != nil || u.Host != host || u.User != nil || u.Hostname() == "" || strings.HasSuffix(host, ":") || len(host) > 260 {
		return false
	}
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	if ip, e := netip.ParseAddr(u.Hostname()); e == nil {
		return ip.Zone() == "" && ip.Is6() == strings.HasPrefix(host, "[")
	}
	if strings.ContainsAny(host, "[]") {
		return false
	}
	for _, label := range strings.Split(u.Hostname(), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
				return false
			}
		}
	}
	return true
}

func authenticatedWeb(next http.Handler, host, secret string) (http.Handler, error) {
	invalid := errors.New("invalid HTTPS web configuration")
	if next == nil || !validWebHost(host) || len(secret) < 32 || len(secret) > 512 {
		return nil, invalid
	}
	distinct := map[rune]bool{}
	for _, c := range secret {
		if c < 33 || c > 126 {
			return nil, invalid
		}
		distinct[c] = true
	}
	if len(distinct) < 12 {
		return nil, invalid
	}
	return &webAccess{cookie: webSessionCookie, next: next, host: host, secret: sha256.Sum256([]byte(secret)), now: time.Now, sessions: make(map[[32]byte]webGrant)}, nil
}

func (a *webAccess) sessionCookie(token string, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{Name: a.cookie, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge}
}

func (a *webAccess) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, loginPage)
		return
	}
	if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		w.WriteHeader(400)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if r.ParseForm() != nil || len(r.PostForm) != 1 || len(r.PostForm["password"]) != 1 {
		w.WriteHeader(400)
		return
	}
	supplied := sha256.Sum256([]byte(r.PostForm.Get("password")))
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	recent := a.failures[:0]
	count := 0
	for _, f := range a.failures {
		if now.Sub(f.at) < time.Minute {
			recent = append(recent, f)
			if f.ip == ip {
				count++
			}
		}
	}
	a.failures = recent
	if count >= 5 || len(recent) >= 30 {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
		return
	}
	if subtle.ConstantTimeCompare(a.secret[:], supplied[:]) != 1 {
		a.failures = append(a.failures, loginFailure{ip, now})
		http.Error(w, "密码不正确，请返回重试。", 401)
		return
	}
	if c, e := r.Cookie(a.cookie); e == nil {
		a.revoke(sha256.Sum256([]byte(c.Value)))
	}
	expires := now.Add(webSessionTTL)
	var oldest [32]byte
	var earliest time.Time
	for k, v := range a.sessions {
		if !now.Before(v.expires) {
			a.revoke(k)
			continue
		}
		if earliest.IsZero() || v.expires.Before(earliest) {
			oldest, earliest = k, v.expires
		}
	}
	if len(a.sessions) >= 32 {
		a.revoke(oldest)
	}
	token := rand.Text()
	ctx, cancel := context.WithTimeout(context.Background(), webSessionTTL)
	a.sessions[sha256.Sum256([]byte(token))] = webGrant{expires, ctx, cancel}
	http.SetCookie(w, a.sessionCookie(token, expires, int(webSessionTTL.Seconds())))
	w.Header().Set("Location", "/")
	w.WriteHeader(303)
}

// An authenticated browser shares family playback state, not the private
// review console. New management routes must never become remote by default.
func familyWebRoute(method, route string) bool {
	if method == http.MethodPost {
		return route == "/api/v1/state"
	}
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	switch route {
	case "/", "/recommend.js", "/subtitles.js", "/api/v1/library", "/api/v1/state", "/api/v1/recommendations":
		return true
	}
	dir, id := path.Split(route)
	switch dir {
	case "/api/v1/media/", "/api/v1/compatible/", "/api/v1/poster/", "/api/v1/backdrop/":
		return id != ""
	}
	return false
}

func (a *webAccess) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	// Browser form submissions need a non-null Origin for login and logout.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.TLS == nil || !strings.EqualFold(r.Host, a.host) || (r.URL.IsAbs() && (r.URL.Scheme != "https" || !strings.EqualFold(r.URL.Host, a.host) || r.URL.User != nil)) || r.URL.RawPath != "" || path.Clean(r.URL.Path) != r.URL.Path {
		w.WriteHeader(403)
		return
	}
	site := r.Header.Get("Sec-Fetch-Site")
	origin := r.Header.Values("Origin")
	if (site != "" && site != "none" && site != "same-origin") || len(origin) > 1 || (len(origin) == 1 && !strings.EqualFold(origin[0], "https://"+a.host)) || (r.Method != "GET" && r.Method != "HEAD" && len(origin) != 1) {
		w.WriteHeader(403)
		return
	}
	if r.URL.Path == "/login" {
		if r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		a.login(w, r)
		return
	}
	cookies := r.CookiesNamed(a.cookie)
	logout := r.URL.Path == "/logout"
	if logout && r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var grant webGrant
	valid := false
	if len(cookies) == 1 {
		key := sha256.Sum256([]byte(cookies[0].Value))
		a.mu.Lock()
		grant = a.sessions[key]
		valid = a.now().Before(grant.expires) && grant.ctx != nil && grant.ctx.Err() == nil
		if !valid || logout {
			a.revoke(key)
		}
		a.mu.Unlock()
	}
	if logout {
		http.SetCookie(w, a.sessionCookie("", time.Unix(1, 0), -1))
		w.Header().Set("Location", "/login")
		w.WriteHeader(303)
		return
	}
	if !valid {
		if r.URL.Path == "/" && r.Method == "GET" {
			w.Header().Set("Location", "/login")
			w.WriteHeader(303)
			return
		}
		w.WriteHeader(401)
		return
	}
	// Report a relative lifetime so the browser need not share the server clock.
	// This check never refreshes a session or opens the media database.
	if r.URL.Path == "/api/v1/session" && r.Method == "GET" {
		w.Header().Set("X-Luma-Session-Millis", strconv.FormatInt(max(0, grant.expires.Sub(a.now()).Milliseconds()), 10))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !a.private && !familyWebRoute(r.Method, r.URL.Path) {
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(grant.ctx, cancel)
	defer stop()
	if grant.ctx.Err() != nil {
		w.WriteHeader(401)
		return
	}
	req := r.Clone(ctx)
	req.Host = "127.0.0.1:18096"
	req.URL.Host, req.URL.Scheme = "", ""
	req.RequestURI = req.URL.RequestURI()
	for _, k := range []string{"Cookie", "Authorization", "Proxy-Authorization", "X-Luma-Pair", "X-Luma-Device", "Forwarded", "X-Forwarded-Host", "X-Forwarded-For", "X-Forwarded-Proto"} {
		req.Header.Del(k)
	}
	if len(origin) == 1 {
		req.Header.Set("Origin", "http://127.0.0.1:18096")
	}
	a.next.ServeHTTP(streamWriter{w, ctx}, req)
}
