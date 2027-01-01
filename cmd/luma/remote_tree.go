package main

import (
	"net/url"
	"path"
	"strings"
	"unicode"
)

// A recursive scan is all-or-nothing. A broken or cyclic provider must not
// replace the active library with a partial snapshot.
const maxRemoteDirectories = 10000

func validRemoteSegment(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	// Reject encoded path separators and dot segments even if an intermediary
	// interprets percent escapes. A literal percent in a display name is fine.
	if decoded, e := url.PathUnescape(name); e == nil && decoded != name {
		if decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\%") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

func remoteTree(base, dir, token string) ([]item, error) {
	if dir != "/" {
		if !strings.HasPrefix(dir, "/") {
			return nil, unavailable
		}
		for _, s := range strings.Split(dir[1:], "/") {
			if !validRemoteSegment(s) {
				return nil, unavailable
			}
		}
	}
	pending := []string{dir}
	seen := map[string]bool{dir: true}
	var items []item
	for i := 0; i < len(pending); i++ {
		current := pending[i]
		batch, err := remotePage(base, current, token, func(name string) error {
			if !validRemoteSegment(name) {
				return unavailable
			}
			if strings.HasPrefix(name, ".") {
				return nil
			}
			child := path.Join(current, name)
			if len(child) > 4096 || len(seen) >= maxRemoteDirectories || seen[child] {
				return unavailable
			}
			seen[child] = true
			pending = append(pending, child)
			return nil
		})
		if err != nil {
			return nil, err
		}
		for _, x := range batch {
			if !validRemoteSegment(x.Name) {
				return nil, unavailable
			}
		}
		items = append(items, batch...)
	}
	return items, nil
}
