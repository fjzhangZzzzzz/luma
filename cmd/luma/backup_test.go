package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func backupRun(t *testing.T, args ...string) {
	t.Helper()
	if err := runBackupCommand(args); err != nil {
		t.Fatal(args[0], err)
	}
}

func TestBackupRestoreLiveWAL(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "owner 1.sqlite")
	snap := filepath.Join(base, "snapshot")
	restored := filepath.Join(base, "recovered")
	meta := metadata{Title: "Synthetic", Year: "2020", Plot: "A synthetic plot long enough to group both cuts."}
	items := []item{{ID: "a", Name: "one.mp4", Source: "Local", details: meta}, {ID: "b", Name: "two.mp4", Source: "Local", details: meta}}
	db, err := openStore(src, items)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = loadPairing(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`PRAGMA journal_mode=WAL;
 PRAGMA wal_autocheckpoint=0;
 UPDATE work_favorites SET favorite=1;
 UPDATE media SET rating='like',reason='story',position=42,duration=180,updated=123 WHERE id='a';
 INSERT INTO linked_devices(digest,expires) VALUES(zeroblob(32),4102444800);
 INSERT INTO device_scopes VALUES(1,'["a"]'),(99,'["b"]');
 INSERT INTO guest_state(device,id,rating) VALUES(1,'a','dislike'),(99,'b','like');
 CREATE TABLE paired_device(id INTEGER PRIMARY KEY,digest BLOB,expires INTEGER);
 INSERT INTO paired_device VALUES(1,zeroblob(32),4102444800);`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE media SET position=99"); err != nil {
		t.Fatal(err)
	}
	backupRun(t, "backup", "-db", src, "-out", snap)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(snap, snapshotName)
	before, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	backupRun(t, "restore", "-from", snap, "-out", restored)
	after, err := os.ReadFile(backupPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source snapshot altered")
	}
	restoredDB, err := openStore(filepath.Join(restored, snapshotName), items)
	if err != nil {
		t.Fatal(err)
	}
	defer restoredDB.Close()
	states, err := readStates(restoredDB)
	if err != nil {
		t.Fatal(err)
	}
	if states["a"] != (state{Favorite: true, Rating: "like", Reason: "story", T: 42, D: 180, At: 123}) || states["b"] != (state{Favorite: true}) {
		t.Fatal("owner work favorite or file-specific progress changed", states)
	}
	for table, count := range map[string]int{"linked_devices": 1, "paired_device": 1, "device_scopes": 2, "guest_state": 2} {
		var n int
		if err = db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != count {
			t.Fatal("live state changed", table)
		}
		if err = restoredDB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal("access survived restore", table)
		}
	}
	if _, err = loadPairing(restoredDB); err != nil {
		t.Fatal(err)
	}
	var seq int
	if err = restoredDB.QueryRow("SELECT seq FROM sqlite_sequence WHERE name='linked_devices'").Scan(&seq); err != nil || seq != 1 {
		t.Fatal("device sequence reset")
	}
}

func TestBackupLegacyAndRefusal(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "owner.sqlite")
	db, err := openStore(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(base, "copy")
	out := filepath.Join(base, "output")
	backupRun(t, "backup", "-db", src, "-out", snap)
	backupRun(t, "restore", "-from", snap, "-out", out)
	for _, args := range [][]string{{"backup", "-db", src, "-out", snap}, {"restore", "-from", snap, "-out", out}, {"restore", "-from", snap, "-out", base}, {"backup"}, {"restore"}, {"invalid"}} {
		if runBackupCommand(args) == nil {
			t.Fatal("should reject", args)
		}
	}
	shadow := filepath.Join(snap, snapshotName+"-wal")
	if err = os.WriteFile(shadow, []byte("unchecked"), 0600); err != nil {
		t.Fatal(err)
	}
	if runBackupCommand([]string{"restore", "-from", snap, "-out", filepath.Join(base, "shadow")}) == nil {
		t.Fatal("snapshot with journal accepted")
	}
	if err = os.Remove(shadow); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(snap, snapshotName)
	if err = os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	rejected := filepath.Join(base, "rejected")
	if err = runBackupCommand([]string{"restore", "-from", snap, "-out", rejected}); err == nil || err.Error() != "snapshot SHA256 mismatch" {
		t.Fatal("tampered archive accepted", err)
	}
	if _, err = os.Stat(rejected); !os.IsNotExist(err) {
		t.Fatal("failed restore left output")
	}
}

func TestBackupRejectsForeignDatabase(t *testing.T) {
	dir := t.TempDir()
	for i, create := range []bool{false, true} {
		src := filepath.Join(dir, fmt.Sprint(i)+".sqlite")
		if create {
			db, err := sql.Open("sqlite", src)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("CREATE TABLE unrelated(id INTEGER)"); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
		if runBackupCommand([]string{"backup", "-db", src, "-out", filepath.Join(dir, "bad")}) == nil {
			t.Fatal("invalid source accepted")
		}
		if _, err := os.Stat(src); !create && !os.IsNotExist(err) {
			t.Fatal("missing source was created")
		}
	}
}
