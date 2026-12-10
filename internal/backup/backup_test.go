package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDocker answers `docker port` with port and `docker exec … pg_dump` with dump.
func fakeDocker(port, dump string, dumpErr error) (Runner, *[][]string) {
	var calls [][]string
	return func(_ context.Context, _ io.Reader, stdout io.Writer, argv ...string) error {
		calls = append(calls, argv)
		switch argv[1] {
		case "port":
			_, err := io.WriteString(stdout, port)
			return err
		case "exec":
			if _, err := io.WriteString(stdout, dump); err != nil {
				return err
			}
			return dumpErr
		}
		return errors.New("unexpected command")
	}, &calls
}

func touch(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(dumpMagic), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestRotateKeepsNewestDailyDumps(t *testing.T) {
	dir := t.TempDir()
	var daily []string
	start := time.Date(2026, 9, 25, 3, 0, 0, 0, time.Local)
	for i := range 20 {
		daily = append(daily, DailyName(start.AddDate(0, 0, i)))
	}
	touch(t, dir, daily...)
	// Not managed by rotation.
	touch(t, dir, "lore-pre-restore-20260901-120000.dump", "lore-2026091.dump", "notes.txt")

	removed, err := Rotate(dir, 14)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 6 || filepath.Base(removed[0]) != "lore-20260925.dump" || filepath.Base(removed[5]) != "lore-20260930.dump" {
		t.Fatalf("removed = %v", removed)
	}
	got := names(t, dir)
	want := append(slices.Clone(daily[6:]), "lore-pre-restore-20260901-120000.dump", "lore-2026091.dump", "notes.txt")
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("left = %v\nwant  %v", got, want)
	}
	// Fewer than keep: nothing to do.
	if removed, err := Rotate(dir, 14); err != nil || len(removed) != 0 {
		t.Fatalf("second rotate = %v, %v", removed, err)
	}
	if _, err := Rotate(dir, 0); err == nil {
		t.Fatal("keep 0 must be rejected")
	}
}

func TestBackupWritesAtomicallyAndOverwritesSameDay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backups")
	run, calls := fakeDocker("0.0.0.0:5433\n[::]:5433\n", dumpMagic+"first", nil)
	tool := Tool{Container: "lore-postgres", DatabaseURL: "postgres://lore:lore@127.0.0.1:5433/lore?sslmode=disable", Run: run}
	now := time.Date(2026, 10, 19, 3, 0, 0, 0, time.Local)

	res, err := tool.Backup(context.Background(), dir, now, 14)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != filepath.Join(dir, "lore-20261019.dump") || res.Size != int64(len(dumpMagic+"first")) {
		t.Fatalf("result = %+v", res)
	}
	exec := (*calls)[1]
	if strings.Join(exec, " ") != "docker exec lore-postgres pg_dump --format=custom --username=lore --dbname=lore" {
		t.Fatalf("dump command = %v", exec)
	}
	if fi, _ := os.Stat(res.Path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("dump mode = %v", fi.Mode())
	}

	// Same day again: the file is replaced.
	tool.Run, _ = fakeDocker("127.0.0.1:5433", dumpMagic+"second", nil)
	if _, err := tool.Backup(context.Background(), dir, now.Add(time.Hour), 14); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(res.Path); string(b) != dumpMagic+"second" {
		t.Fatalf("same-day dump not replaced: %q", b)
	}

	// A failing or garbage dump keeps the previous file and leaves no temp files.
	for _, run := range []Runner{
		first(fakeDocker("127.0.0.1:5433", dumpMagic+"partial", errors.New("connection lost"))),
		first(fakeDocker("127.0.0.1:5433", "pg_dump: error: …", nil)),
	} {
		tool.Run = run
		if _, err := tool.Backup(context.Background(), dir, now, 14); err == nil {
			t.Fatal("failed dump must return an error")
		}
		if b, _ := os.ReadFile(res.Path); string(b) != dumpMagic+"second" {
			t.Fatalf("failed dump clobbered the file: %q", b)
		}
		if got := names(t, dir); len(got) != 1 {
			t.Fatalf("leftovers: %v", got)
		}
	}
}

func TestBackupRefusesForeignContainer(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ url, port string }{
		{"postgres://lore:lore@127.0.0.1:5433/lore", "0.0.0.0:5432"},
		{"postgres://lore:lore@db.example.com:5433/lore", "0.0.0.0:5433"},
	} {
		run, calls := fakeDocker(tc.port, dumpMagic, nil)
		tool := Tool{Container: "lore-postgres", DatabaseURL: tc.url, Run: run}
		if _, err := tool.Backup(context.Background(), dir, time.Now(), 14); err == nil {
			t.Fatalf("%s via %s must be refused", tc.url, tc.port)
		}
		for _, c := range *calls {
			if c[1] == "exec" {
				t.Fatalf("pg_dump ran for %s", tc.url)
			}
		}
		if err := tool.Restore(context.Background(), writeDump(t, dir)); err == nil {
			t.Fatalf("restore into %s must be refused", tc.url)
		}
	}
}

func TestRestoreRejectsNonDump(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sql")
	if err := os.WriteFile(path, []byte("SELECT 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, calls := fakeDocker("127.0.0.1:5433", "", nil)
	tool := Tool{Container: "c", DatabaseURL: "postgres://lore@127.0.0.1:5433/lore", Run: run}
	if err := tool.Restore(context.Background(), path); err == nil || len(*calls) != 0 {
		t.Fatalf("restore of a non-dump: err=%v calls=%v", err, *calls)
	}
}

func writeDump(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "in.dump")
	if err := os.WriteFile(p, []byte(dumpMagic), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func first(r Runner, _ *[][]string) Runner { return r }
