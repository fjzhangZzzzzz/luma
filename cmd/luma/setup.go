package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type localSetup struct {
	Local     string `json:"local"`
	Recursive bool   `json:"recursive"`
	DB        string `json:"db"`
	WebPort   int    `json:"webPort"`
}

var invalidSetupPath = errors.New("choose a local filesystem path with an existing directory and no symbolic links")

// Reject URLs, SQLite URI parameters, UNC/device paths and drive-relative
// paths before doing filesystem I/O. Resolve relative wizard answers once.
func setupPath(raw string) (string, error) {
	volume := filepath.VolumeName(raw)
	if raw == "" || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 ||
		strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `\\`) ||
		len(volume) > 2 || (volume != "" && !filepath.IsAbs(raw)) || strings.ContainsAny(raw[len(volume):], ":?#") {
		return "", invalidSetupPath
	}
	abs, e := filepath.Abs(raw)
	if e != nil || len(abs) > 4096 || len(filepath.VolumeName(abs)) > 2 {
		return "", invalidSetupPath
	}
	if runtime.GOOS == "windows" && !filepath.IsLocal(strings.TrimPrefix(abs[len(filepath.VolumeName(abs)):], `\`)) && filepath.Dir(abs) != abs {
		return "", invalidSetupPath
	}
	return abs, nil
}

func setupDirectory(dir string) error {
	// Check ancestors in order so a nested symlink is never followed.
	parent := filepath.Dir(dir)
	if parent != dir {
		if e := setupDirectory(parent); e != nil {
			return e
		}
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return invalidSetupPath
	}
	return nil
}

func (s localSetup) validate(config string) error {
	if s.WebPort < 1024 || s.WebPort > 65535 || s.WebPort == 18097 {
		return errors.New("use a Web port from 1024 to 65535 other than 18097")
	}
	for _, p := range []string{s.Local, s.DB} {
		if abs, e := setupPath(p); e != nil || abs != p || !filepath.IsAbs(p) {
			return invalidSetupPath
		}
	}
	if e := setupDirectory(s.Local); e != nil {
		return e
	}
	dir, e := os.Open(s.Local)
	if e != nil {
		return invalidSetupPath
	}
	_, e = dir.Readdirnames(1)
	dir.Close()
	if e != nil && e != io.EOF {
		return errors.New("cannot read local media directory")
	}
	if e = setupDirectory(filepath.Dir(s.DB)); e != nil {
		return e
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if s.DB+suffix == config || (runtime.GOOS == "windows" && strings.EqualFold(s.DB+suffix, config)) {
			return errors.New("choose a configuration path separate from the database and its side files")
		}
	}
	info, e := os.Lstat(s.DB)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil || !info.Mode().IsRegular() {
		return errors.New("expected a regular SQLite database file")
	}
	f, e := os.OpenFile(s.DB, os.O_RDWR, 0)
	if e != nil {
		return errors.New("cannot open the database for reading and writing")
	}
	defer f.Close()
	var header [16]byte
	if info.Size() != 0 {
		if _, e = io.ReadFull(f, header[:]); e != nil || string(header[:]) != "SQLite format 3\x00" {
			return errors.New("existing database file is not SQLite")
		}
	}
	return nil
}

func readLocalSetup(name string) (localSetup, error) {
	var s localSetup
	invalid := errors.New("invalid local configuration; expected only local, recursive, db and webPort")
	info, e := os.Lstat(name)
	if e != nil || !info.Mode().IsRegular() || info.Size() > 32768 {
		return s, invalid
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return s, errors.New("configuration must be private; set its permissions to 0600")
	}
	f, e := os.Open(name)
	if e != nil {
		return s, invalid
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(info, opened) {
		return s, invalid
	}
	d := json.NewDecoder(io.LimitReader(f, 32769))
	fields := map[string]any{"local": &s.Local, "recursive": &s.Recursive, "db": &s.DB, "webPort": &s.WebPort}
	if !advisorObject(d, fields) || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return s, invalid
	}
	return s, nil
}

func promptLocalSetup(name string, in io.Reader, out io.Writer) (localSetup, error) {
	var s localSetup
	scanner := bufio.NewScanner(in)
	ask := func(label string) (string, error) {
		if _, e := fmt.Fprint(out, label); e != nil {
			return "", e
		}
		if !scanner.Scan() {
			return "", errors.New("setup cancelled before all questions were answered")
		}
		return strings.TrimSpace(scanner.Text()), nil
	}
	media, e := ask("Local media directory: ")
	if e != nil {
		return s, e
	}
	if s.Local, e = setupPath(media); e != nil {
		return s, e
	}
	recursive, e := ask("Include subdirectories? [y/N] ")
	if e != nil {
		return s, e
	}
	switch strings.ToLower(recursive) {
	case "y", "yes", "是":
		s.Recursive = true
	case "", "n", "no", "否":
	default:
		return s, errors.New("answer yes or no for subdirectories")
	}
	db, e := ask("SQLite database [library.sqlite beside the configuration]: ")
	if e != nil {
		return s, e
	}
	if db == "" {
		db = filepath.Join(filepath.Dir(name), "library.sqlite")
	}
	if s.DB, e = setupPath(db); e != nil {
		return s, e
	}
	port, e := ask("Local Web port [18096]: ")
	if e != nil {
		return s, e
	}
	s.WebPort = 18096
	if port != "" {
		s.WebPort, e = strconv.Atoi(port)
		if e != nil {
			return s, errors.New("expected a numeric Web port")
		}
	}
	return s, nil
}

func setupArgs(args []string, in io.Reader, out io.Writer) ([]string, error) {
	offline := len(args) == 3 && args[2] == "-index-only"
	if (len(args) != 2 && !offline) || (args[0] != "setup" && args[0] != "-config") || strings.HasPrefix(args[1], "-") {
		return nil, errors.New("usage: luma setup PATH [-index-only] or luma -config PATH [-index-only]")
	}
	name, e := setupPath(args[1])
	if e != nil {
		return nil, e
	}
	if e = setupDirectory(filepath.Dir(name)); e != nil {
		return nil, e
	}
	var s localSetup
	create := args[0] == "setup"
	if create {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			return nil, errors.New("choose an unused configuration filename")
		}
		s, e = promptLocalSetup(name, in, out)
	} else {
		s, e = readLocalSetup(name)
	}
	if e != nil {
		return nil, e
	}
	if e = s.validate(name); e != nil {
		return nil, e
	}
	if create {
		f, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, errors.New("cannot create a new private configuration file")
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		e = enc.Encode(s)
		if closeErr := f.Close(); e != nil || closeErr != nil {
			return nil, errors.New("could not finish writing configuration")
		}
	}
	flags := []string{"-local", s.Local, "-recursive=" + strconv.FormatBool(s.Recursive), "-db", s.DB, "-web-port", strconv.Itoa(s.WebPort)}
	if offline {
		flags = append(flags, "-index-only")
	}
	return flags, nil
}
