// Package scripts bundles the offline catalog exporter with the server.
package scripts

import (
	_ "embed"
	"os"
)

//go:embed jellyfin_catalog.py
var exporter string

// WriteExporter creates a private copy without opening any media or database.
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
