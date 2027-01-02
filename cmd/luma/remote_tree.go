package main

import (
	"net/url"
	"path"
	"strings"
	"unicode"
)

// 递归扫描必须完整成功。若服务商出现故障或返回循环引用，
// 不得用不完整的快照替换当前媒体库。
const maxRemoteDirectories = 10000

func validRemoteSegment(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	// 拒绝编码后的路径分隔符和点路径段，防止中间节点解码百分号转义。
	// 显示名称中可以包含普通百分号。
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
