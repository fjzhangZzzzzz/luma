package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestSetupRoundTrip(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "演示 media")
	if e := os.Mkdir(media, 0700); e != nil {
		t.Fatal(e)
	}
	cfg := filepath.Join(root, "luma.json")
	db := filepath.Join(root, "library.sqlite")
	out := new(bytes.Buffer)
	args, e := setupArgs([]string{"setup", cfg}, strings.NewReader(media+"\n\n\n\n"), out)
	if e != nil {
		t.Fatal(e)
	}
	if want := []string{"-local", media, "-recursive=false", "-db", db, "-web-port", "18096"}; !reflect.DeepEqual(args, want) {
		t.Fatal(args)
	}
	if _, e = os.Stat(db); !os.IsNotExist(e) {
		t.Fatal("wizard opened a new database")
	}
	b, e := os.ReadFile(cfg)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]any
	if json.Unmarshal(b, &fields) != nil || len(fields) != 4 || fields["local"] != media || fields["db"] != db || fields["recursive"] != false || fields["webPort"] != float64(18096) {
		t.Fatal("unexpected persisted settings")
	}
	if _, e = setupArgs([]string{"setup", cfg}, strings.NewReader(media+"\ny\n\n18196\n"), out); e == nil {
		t.Fatal("existing config overwritten")
	}
	if now, e := os.ReadFile(cfg); e != nil || !bytes.Equal(now, b) {
		t.Fatal("config changed")
	}
	store, e := openStore(db, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Close(); e != nil {
		t.Fatal(e)
	}
	loaded, e := setupArgs([]string{"-config", cfg}, nil, nil)
	if e != nil || !reflect.DeepEqual(args, loaded) {
		t.Fatalf("failed to reload: %v", e)
	}
	cfg2 := filepath.Join(root, "second.json")
	args, e = setupArgs([]string{"setup", cfg2}, strings.NewReader(media+"\r\nyes\r\n"+db+"\r\n18196\r\n"), io.Discard)
	if e != nil || args[2] != "-recursive=true" || args[6] != "18196" {
		t.Fatal("custom options not retained")
	}
	if runtime.GOOS != "windows" {
		if info, e := os.Stat(cfg); e != nil || info.Mode().Perm() != 0600 {
			t.Fatal("configuration not private")
		}
		if e = os.Chmod(cfg, 0644); e != nil {
			t.Fatal(e)
		}
		if _, e = setupArgs([]string{"-config", cfg}, nil, nil); e == nil {
			t.Fatal("read public configuration")
		}
	}
}

func TestSetupRejectsInvalid(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "luma.json")
	other := filepath.Join(root, "other.txt")
	if _, e := setupArgs([]string{"setup", filepath.Join(root, "library.sqlite-wal")}, strings.NewReader(root+"\nn\n\n\n"), io.Discard); e == nil {
		t.Fatal("configuration overlaps SQLite side file")
	}
	if e := os.WriteFile(other, []byte("existing data"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, args := range [][]string{{}, {"setup"}, {"-config"}, {"setup", cfg, "-tv"}, {"-config", cfg, "-openlist", "hidden"}, {"setup", "https://example.invalid/config"}, {"setup", "--flag"}} {
		if _, e := setupArgs(args, strings.NewReader(""), io.Discard); e == nil {
			t.Fatal("accepted invalid arguments")
		}
	}
	for _, input := range []string{
		"", root + "\n", "\ny\n\n\n", "https://example.invalid\nno\n\n\n", `\\server\share` + "\nno\n\n\n",
		other + "\nno\n\n\n", root + "\nmaybe\n\n\n", root + "\ny\n" + cfg + "\n18096\n",
		root + "\ny\n" + root + "\n18096\n", root + "\nn\n" + other + "\n18096\n",
		root + "\ny\nfile:test?mode=memory\n18096\n", root + "\nn\n:memory:\n\n",
		root + "\nn\n\n1023\n", root + "\nn\n\n18097\n", root + "\ny\n\n65536\n", root + "\nn\n\nword\n",
	} {
		if _, e := setupArgs([]string{"setup", cfg}, strings.NewReader(input), io.Discard); e == nil {
			t.Fatal("invalid answer accepted")
		}
		if _, e := os.Stat(cfg); !os.IsNotExist(e) {
			t.Fatal("invalid setup created a file")
		}
	}
	data, _ := json.Marshal(localSetup{root, false, filepath.Join(root, "db.sqlite"), 18096})
	for _, text := range []string{
		"{}", string(data) + " {}", strings.Replace(string(data), "{", `{"local":"other",`, 1),
		strings.Replace(string(data), "{", `{"openlist":"https://example.invalid",`, 1),
		strings.Replace(string(data), "{", `{"key":"secret",`, 1), strings.Replace(string(data), "false", "null", 1),
		strings.Replace(string(data), "18096", "18097", 1), strings.Repeat(" ", 33000) + string(data),
	} {
		if e := os.WriteFile(cfg, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := setupArgs([]string{"-config", cfg}, nil, nil); e == nil || strings.Contains(e.Error(), "secret") {
			t.Fatal("unsafe configuration")
		}
	}
	if b, e := os.ReadFile(other); e != nil || string(b) != "existing data" {
		t.Fatal("changed non-database file")
	}
}

func TestSetupSymlink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "alias")
	if e := os.Symlink(t.TempDir(), link); e != nil {
		t.Skip("symlinks unavailable")
	}
	if _, e := setupArgs([]string{"setup", filepath.Join(root, "luma.json")}, strings.NewReader(link+"\nn\n\n\n"), io.Discard); e == nil {
		t.Fatal("followed media symlink")
	}
	if _, e := setupArgs([]string{"setup", filepath.Join(link, "luma.json")}, strings.NewReader(root+"\nn\n\n\n"), io.Discard); e == nil {
		t.Fatal("followed configuration symlink")
	}
}

func TestSetupIndexOnly(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "offline.json")
	flags, err := setupArgs([]string{"setup", cfg, "-index-only"}, strings.NewReader(root+"\ny\n\n18196\n"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-local", root, "-recursive=true", "-db", filepath.Join(root, "library.sqlite"), "-web-port", "18196", "-index-only"}
	if !reflect.DeepEqual(flags, want) {
		t.Fatalf("unexpected setup flags %v", flags)
	}
	replay, err := setupArgs([]string{"-config", cfg, "-index-only"}, nil, io.Discard)
	if err != nil || !reflect.DeepEqual(replay, want) {
		t.Fatalf("unexpected replay %v %v", replay, err)
	}
	normal, err := setupArgs([]string{"-config", cfg}, nil, io.Discard)
	if err != nil || !reflect.DeepEqual(normal, want[:len(want)-1]) {
		t.Fatal("index-only persisted")
	}
	for _, extra := range [][]string{{"-index-only=false"}, {"-index-only", "-tv"}, {"-index-only", "-index-only"}} {
		if _, err = setupArgs(append([]string{"-config", cfg}, extra...), nil, io.Discard); err == nil {
			t.Fatal("unexpected configuration override")
		}
	}
}
