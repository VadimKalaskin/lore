// Package backup dumps and restores the lore database with the pg_dump and
// pg_restore of the PostgreSQL container, so no local
// PostgreSQL client is needed.
package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// dumpMagic starts every pg_dump custom-format archive.
const dumpMagic = "PGDMP"

// dailyName matches the files that rotation manages; anything else in the
// directory (pre-restore dumps, notes) is left alone.
var dailyName = regexp.MustCompile(`^lore-\d{8}\.dump$`)

// Runner runs argv with optional stdin and stdout. Tests inject fakes; the
// default runs the command and puts its stderr into the error.
type Runner func(ctx context.Context, stdin io.Reader, stdout io.Writer, argv ...string) error

// ExecRunner runs commands with os/exec.
func ExecRunner(ctx context.Context, stdin io.Reader, stdout io.Writer, argv ...string) error {
	var stderr bytes.Buffer
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, &stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s: %w: %s", strings.Join(argv[:min(len(argv), 3)], " "), err, msg)
		}
		return fmt.Errorf("%s: %w", strings.Join(argv[:min(len(argv), 3)], " "), err)
	}
	return nil
}

// Tool dumps and restores one database through `docker exec`.
type Tool struct {
	Container   string // container name or id running PostgreSQL
	DatabaseURL string // the database to dump or overwrite
	Run         Runner
}

// Target is the database a Tool works on, parsed from DatabaseURL.
type Target struct {
	Host     string
	Port     uint16
	User     string
	Database string
}

func (t Target) String() string {
	return fmt.Sprintf("%s@%s/%s", t.User, net.JoinHostPort(t.Host, strconv.Itoa(int(t.Port))), t.Database)
}

// Target parses DatabaseURL.
func (t Tool) Target() (Target, error) {
	cfg, err := pgconn.ParseConfig(t.DatabaseURL)
	if err != nil {
		return Target{}, fmt.Errorf("parse database url: %w", err)
	}
	return Target{Host: cfg.Host, Port: cfg.Port, User: cfg.User, Database: cfg.Database}, nil
}

// check makes sure the container is the server behind DatabaseURL: the URL
// must point at loopback and the container must publish 5432 on that port.
// Without it `restore` could overwrite a different database than the one
// the config names.
func (t Tool) check(ctx context.Context) (Target, error) {
	tg, err := t.Target()
	if err != nil {
		return tg, err
	}
	if ip := net.ParseIP(tg.Host); tg.Host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return tg, fmt.Errorf("database %s is not on loopback; backup works only with the local container", tg)
	}
	var out bytes.Buffer
	if err := t.Run(ctx, nil, &out, "docker", "port", t.Container, "5432/tcp"); err != nil {
		return tg, fmt.Errorf("container %q: %w", t.Container, err)
	}
	want := strconv.Itoa(int(tg.Port))
	for _, line := range strings.Fields(out.String()) {
		if _, port, err := net.SplitHostPort(line); err == nil && port == want {
			return tg, nil
		}
	}
	return tg, fmt.Errorf("container %q publishes 5432 on %q, but the database url uses port %s",
		t.Container, strings.TrimSpace(out.String()), want)
}

// Result describes a finished backup.
type Result struct {
	Path    string
	Size    int64
	Removed []string // rotated-out dumps
}

// DailyName is the dump file name for day now (local time).
func DailyName(now time.Time) string { return "lore-" + now.Format("20060102") + ".dump" }

// Backup dumps the database into dir/lore-YYYYMMDD.dump (replacing a dump
// of the same day) and keeps the newest keep daily dumps.
func (t Tool) Backup(ctx context.Context, dir string, now time.Time, keep int) (Result, error) {
	path := filepath.Join(dir, DailyName(now))
	if err := t.Dump(ctx, path); err != nil {
		return Result{}, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return Result{}, err
	}
	removed, err := Rotate(dir, keep)
	return Result{Path: path, Size: fi.Size(), Removed: removed}, err
}

// Dump writes a custom-format dump to path atomically: into a temporary file
// in the same directory, then fsync and rename. A failed dump leaves the
// previous file untouched.
func (t Tool) Dump(ctx context.Context, path string) error {
	tg, err := t.check(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".lore-*.dump.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	err = t.Run(ctx, nil, tmp, "docker", "exec", t.Container,
		"pg_dump", "--format=custom", "--username="+tg.User, "--dbname="+tg.Database)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("pg_dump %s: %w", tg, err)
	}
	if err := checkDump(tmp.Name()); err != nil {
		return fmt.Errorf("pg_dump %s: %w", tg, err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("rename dump: %w", err)
	}
	return syncDir(dir)
}

// Restore loads a custom-format dump into the database of DatabaseURL,
// replacing the objects the dump contains, in one transaction: on error
// nothing changes.
func (t Tool) Restore(ctx context.Context, path string) error {
	if err := checkDump(path); err != nil {
		return err
	}
	tg, err := t.check(ctx)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	err = t.Run(ctx, f, io.Discard, "docker", "exec", "-i", t.Container,
		"pg_restore", "--username="+tg.User, "--dbname="+tg.Database,
		"--clean", "--if-exists", "--no-owner", "--single-transaction", "--exit-on-error")
	if err != nil {
		return fmt.Errorf("pg_restore into %s: %w", tg, err)
	}
	return nil
}

// checkDump verifies that path looks like a custom-format dump.
func checkDump(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(dumpMagic))
	if _, err := io.ReadFull(f, head); err != nil || string(head) != dumpMagic {
		return fmt.Errorf("%s is not a pg_dump custom-format archive", path)
	}
	return nil
}

// Rotate deletes all but the newest keep daily dumps in dir and returns the
// removed paths. Names sort by date, so the newest come last.
func Rotate(dir string, keep int) ([]string, error) {
	if keep < 1 {
		return nil, errors.New("rotate: keep must be at least 1")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var daily []string
	for _, e := range entries {
		if e.Type().IsRegular() && dailyName.MatchString(e.Name()) {
			daily = append(daily, e.Name())
		}
	}
	slices.Sort(daily)
	var removed []string
	for _, name := range daily[:max(0, len(daily)-keep)] {
		p := filepath.Join(dir, name)
		if err := os.Remove(p); err != nil {
			return removed, fmt.Errorf("rotate: %w", err)
		}
		removed = append(removed, p)
	}
	return removed, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// Directory fsync is best-effort; some filesystems refuse it.
	_ = d.Sync()
	return nil
}
