// Package scripts 将离线目录导出工具随服务端一起打包。
package scripts

import (
	_ "embed"
	"os"
)

//go:embed jellyfin_catalog.py
var exporter string

// WriteExporter 创建私有副本，期间不打开媒体或数据库。
func WriteExporter() error {
	f, err := os.OpenFile("jellyfin_catalog.py", os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(exporter)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
