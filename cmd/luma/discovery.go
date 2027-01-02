package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errDiscovery = errors.New("candidate subscription unavailable or invalid")

type discoveryIssue string

func (e discoveryIssue) Error() string { return "subscription failure: " + string(e) }
func (e discoveryIssue) Unwrap() error { return errDiscovery }
func discoveryFailure(source string, err error) string {
	if reason, ok := err.(discoveryIssue); ok {
		return source + ":" + string(reason)
	}
	return source
}

// 保留配置顺序。只报告来源序号，避免在帮助、错误和日志中泄露地址。
type discoverySources []string

func (s *discoverySources) String() string { return "" }
func (s *discoverySources) Set(value string) error {
	if value != "" && !slices.Contains(*s, value) {
		*s = append(*s, value)
	}
	return nil
}
func (s discoverySources) valid() bool {
	for _, endpoint := range s {
		if !validDiscoveryURL(endpoint) {
			return false
		}
	}
	return true
}
func (s discoverySources) refresh(kind string, load func(string) error) []string {
	var failed []string
	for i, endpoint := range s {
		if err := load(endpoint); err != nil {
			issue := discoveryFailure(kind, err)
			if len(s) > 1 {
				issue = kind + "#" + strconv.Itoa(i+1) + strings.TrimPrefix(issue, kind)
			}
			failed = append(failed, issue)
		}
	}
	return failed
}

const maxDiscoveryBytes = 4 << 20

func validDiscoveryURL(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 2048 || u.User != nil || !validWebHost(u.Host) || strings.ContainsAny(raw, "?#%\\") || u.String() != raw || u.RawPath != "" {
		return false
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return false
	}
	return u.Path == "" || path.Clean(u.Path) == u.Path
}

// 只从已配置的文档提取候选项。禁止请求文档中指定的资源，
// 错误信息中也不得暴露服务商 URL。
func discover(ctx context.Context, db *sql.DB, endpoint string, rules ...ratingRule) error {
	if endpoint == "" {
		return nil
	}
	return fetchSubscription(ctx, endpoint, func(data []byte) error {
		if err := initQueue(db); err != nil {
			return err
		}
		return importFeed(db, data, rules...)
	})
}

func fetchSubscription(ctx context.Context, endpoint string, apply func([]byte) error) error {
	return fetchDocument(ctx, endpoint, []string{"application/json"}, apply)
}

func discoverSyndication(ctx context.Context, db *sql.DB, endpoint string, rules ...ratingRule) error {
	if endpoint == "" {
		return nil
	}
	types := []string{"application/rss+xml", "application/atom+xml", "application/xml", "text/xml"}
	return fetchDocument(ctx, endpoint, types, func(data []byte) error {
		feed, err := syndicationJSON(data)
		if err != nil {
			return err
		}
		if err := initQueue(db); err != nil {
			return err
		}
		return importFeed(db, feed, rules...)
	})
}

// 仅已登记的公开发行页和同站详情沿用环境代理。私有订阅保持直连。
func publicPublisherPage(endpoint string) bool {
	if isPublisher(endpoint) {
		return true
	}
	for release := range publisherNames {
		if suffix, ok := strings.CutPrefix(endpoint, publisherOrigin(release)); ok && publisherDetail.MatchString(suffix) {
			return true
		}
	}
	return false
}

func fetchDocument(ctx context.Context, endpoint string, types []string, apply func([]byte) error) error {
	if !validDiscoveryURL(endpoint) {
		return errDiscovery
	}
	return fetchValidatedDocument(ctx, endpoint, types, apply, publicPublisherPage(endpoint))
}
func fetchValidatedDocument(ctx context.Context, endpoint string, types []string, apply func([]byte) error, useProxy bool) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
	if useProxy {
		transport.Proxy = http.ProxyFromEnvironment
	}
	c := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer c.CloseIdleConnections()
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return errDiscovery
			case <-time.After(250 * time.Millisecond):
			}
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if e != nil {
			return errDiscovery
		}
		req.Header.Set("Accept", strings.Join(types, ", "))
		req.Header.Set("Accept-Encoding", "identity")
		res, e := c.Do(req)
		if e != nil {
			continue
		}
		if res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 {
			res.Body.Close()
			continue
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode == 401 || res.StatusCode == 403:
			return discoveryIssue("restricted")
		case res.StatusCode == 429:
			return discoveryIssue("limited")
		case res.StatusCode >= 300 && res.StatusCode < 400:
			return discoveryIssue("redirect")
		case res.StatusCode != 200:
			if isPublisher(endpoint) {
				return discoveryIssue("response")
			}
			return discoveryIssue("unavailable")
		}
		typ, params, e := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if e != nil || !slices.Contains(types, typ) || len(res.Header.Values("Content-Type")) != 1 || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) || res.Header.Get("Content-Encoding") != "" || res.ContentLength > maxDiscoveryBytes {
			return discoveryIssue("format")
		}
		data, e := io.ReadAll(io.LimitReader(res.Body, maxDiscoveryBytes+1))
		if e != nil || len(data) > maxDiscoveryBytes || ctx.Err() != nil {
			return errDiscovery
		}
		if apply(data) != nil {
			return discoveryIssue("rejected")
		}
		return nil
	}
	return discoveryIssue("unavailable")
}
