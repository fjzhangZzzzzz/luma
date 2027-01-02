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
	"strings"
	"time"
)

var errDiscovery = errors.New("candidate subscription unavailable or invalid")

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

// Only a configured document can contribute candidates. Never request
// resources named by the document or expose the provider URL in errors.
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

func fetchDocument(ctx context.Context, endpoint string, types []string, apply func([]byte) error) error {
	if !validDiscoveryURL(endpoint) {
		return errDiscovery
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := &http.Client{
		Transport:     &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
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
		typ, params, e := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if res.StatusCode != 200 || e != nil || !slices.Contains(types, typ) || len(res.Header.Values("Content-Type")) != 1 || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) || res.Header.Get("Content-Encoding") != "" || res.ContentLength > maxDiscoveryBytes {
			return errDiscovery
		}
		data, e := io.ReadAll(io.LimitReader(res.Body, maxDiscoveryBytes+1))
		if e != nil || len(data) > maxDiscoveryBytes || ctx.Err() != nil {
			return errDiscovery
		}
		if apply(data) != nil {
			return errDiscovery
		}
		return nil
	}
	return errDiscovery
}
