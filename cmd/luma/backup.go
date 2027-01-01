package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const snapshotName = "library.sqlite"

func runBackupCommand(args []string) error {
	if len(args) == 0 || (args[0] != "backup" && args[0] != "restore") {
		return errors.New("expected backup or restore")
	}
	restore := args[0] == "restore"
	inputFlag := "db"
	if restore {
		inputFlag = "from"
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	input := flags.String(inputFlag, "", "source")
	output := flags.String("out", "", "new directory")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *input == "" || *output == "" {
		return fmt.Errorf("usage: luma %s -%s SOURCE -out NEW_DIRECTORY", args[0], inputFlag)
	}
	src, err := setupPath(*input)
	if err != nil {
		return err
	}
	dst, err := setupPath(*output)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return errors.New("output must be a new directory")
	}
	// Only publish validated data, and never open a snapshot for writing.
	stage, err := os.MkdirTemp(filepath.Dir(dst), ".luma-prepare-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dbPath := filepath.Join(stage, snapshotName)
	if restore {
		err = copySnapshot(src, dbPath)
	} else {
		err = vacuumSnapshot(src, dbPath)
	}
	if err != nil {
		return err
	}
	if err = os.Chmod(dbPath, 0600); err != nil {
		return err
	}
	if err = checkSnapshot(dbPath, restore); err != nil {
		return err
	}
	// Mkdir reserves the final destination without replacing an existing
	// directory, including an empty one created during the snapshot.
	if err = os.Mkdir(dst, 0700); err != nil {
		return err
	}
	if !restore {
		f, err := os.Open(dbPath)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return err
		}
		sum := fmt.Sprintf("%x  %s\n", hash.Sum(nil), snapshotName)
		if err = os.WriteFile(filepath.Join(dst, "SHA256SUMS"), []byte(sum), 0600); err != nil {
			return err
		}
	}
	return os.Rename(dbPath, filepath.Join(dst, snapshotName))
}

func sqliteFile(path, mode string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash, RawQuery: "mode=" + mode}).String()
}

func vacuumSnapshot(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("expected an existing Luma SQLite database")
	}
	db, err := sql.Open("sqlite", sqliteFile(src, "ro"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		return err
	}
	// SQLite reads a single committed view including WAL frames.
	_, err = db.Exec("VACUUM INTO ?", dst)
	return err
}

func copySnapshot(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return errors.New("expected a snapshot directory")
	}
	dir, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := dir.Lstat(snapshotName + suffix); !errors.Is(err, os.ErrNotExist) {
			return errors.New("snapshot must be a standalone SQLite file")
		}
	}
	manifest := sidecar(dir, "SHA256SUMS", 256)
	info, err = dir.Lstat(snapshotName)
	if err != nil || !info.Mode().IsRegular() || len(manifest) == 0 {
		return errors.New("invalid snapshot files")
	}
	input, err := dir.Open(snapshotName)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(output, hash), input)
	if err == nil {
		err = output.Sync()
	}
	closeErr := output.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if string(manifest) != fmt.Sprintf("%x  %s\n", hash.Sum(nil), snapshotName) {
		return errors.New("snapshot SHA256 mismatch")
	}
	return nil
}

func checkSnapshot(path string, restore bool) error {
	db, err := sql.Open("sqlite", sqliteFile(path, "rw"))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	var status string
	if err = db.QueryRow("PRAGMA journal_mode=DELETE").Scan(&status); err != nil || status != "delete" {
		return errors.New("cannot isolate snapshot journal")
	}
	if _, err = db.Exec("PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&status); err != nil || status != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	if _, err = db.Exec("SELECT id,name,source,favorite,rating,reason,position,duration,updated FROM media LIMIT 0"); err != nil {
		return errors.New("not a Luma media database")
	}
	if !restore {
		return nil
	}
	if _, err = db.Exec("PRAGMA secure_delete=ON"); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// trusted_schema does not stop ordinary SQL triggers from modifying
	// owner feedback during the deletes. Only allow the trigger created by Luma.
	var unexpected bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND sql IS NOT ?)", "CREATE TRIGGER "+removeDeviceScope).Scan(&unexpected); err != nil {
		return err
	}
	if unexpected {
		return errors.New("unexpected trigger in restore database")
	}
	var cleared []string
	for _, table := range []string{"guest_state", "device_scopes", "linked_devices", "paired_device"} {
		// SQLite resolves identifiers case-insensitively. Reject views and
		// virtual tables rather than assuming the device state is absent.
		var kind string
		err = tx.QueryRow("SELECT type FROM pragma_table_list WHERE schema='main' AND name=? COLLATE NOCASE", table).Scan(&kind)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if kind != "table" {
			return errors.New("unexpected device object in restore database")
		}
		if _, err = tx.Exec("DELETE FROM " + table); err != nil {
			return err
		}
		cleared = append(cleared, table)
	}
	for _, table := range cleared {
		var n int
		if err = tx.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			return errors.New("device or guest data survived cleanup")
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&status); err != nil || status != "ok" {
		return errors.New("restored database failed integrity check")
	}
	return nil
}
