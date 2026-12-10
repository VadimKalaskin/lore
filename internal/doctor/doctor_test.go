package doctor

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/install"
)

func TestOllamaCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"bge-m3:latest"}]}`))
	}))
	defer srv.Close()

	client := srv.Client()
	st, detail := OllamaCheck(config.OllamaConfig{URL: srv.URL, Model: "bge-m3"}, client).Run(context.Background())
	if st != OK {
		t.Fatalf("status %s: %s", st, detail)
	}
	st, _ = OllamaCheck(config.OllamaConfig{URL: srv.URL, Model: "nomic"}, client).Run(context.Background())
	if st != Warn {
		t.Fatalf("missing model must warn, got %s", st)
	}
	st, _ = OllamaCheck(config.OllamaConfig{URL: "http://127.0.0.1:1", Model: "bge-m3"}, client).Run(context.Background())
	if st != Warn {
		t.Fatalf("unreachable ollama must warn, got %s", st)
	}
}

func TestRunAndPrint(t *testing.T) {
	checks := []Check{
		{Name: "a", Run: func(context.Context) (Status, string) { return OK, "fine" }},
		{Name: "slow", Run: func(ctx context.Context) (Status, string) {
			<-ctx.Done()
			return Fail, ctx.Err().Error()
		}},
	}
	res := Run(context.Background(), checks, 20*time.Millisecond)
	var buf bytes.Buffer
	if Print(&buf, res) {
		t.Fatal("Print must report failure")
	}
	if !strings.Contains(buf.String(), "[FAIL] slow") || !strings.Contains(buf.String(), "[OK  ] a") {
		t.Fatalf("unexpected output:\n%s", buf.String())
	}
}

func TestBackupCheck(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.Local)
	if st, _ := BackupCheck(dir, now).Run(context.Background()); st != Warn {
		t.Fatalf("empty dir: %s", st)
	}
	path := filepath.Join(dir, "lore-20261019.dump")
	if err := os.WriteFile(path, []byte("PGDMP"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now.Add(-3*time.Hour), now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st, detail := BackupCheck(dir, now).Run(context.Background()); st != OK || !strings.Contains(detail, "1 dumps") {
		t.Fatalf("fresh dump: %s %s", st, detail)
	}
	if st, _ := BackupCheck(dir, now.Add(72*time.Hour)).Run(context.Background()); st != Warn {
		t.Fatalf("stale dump: %s", st)
	}
}

func TestSystemdCheck(t *testing.T) {
	dir := t.TempDir()
	if st, detail := SystemdCheck(dir, nil).Run(context.Background()); st != Warn || !strings.Contains(detail, "lore.service not installed") ||
		!strings.Contains(detail, "lore install systemd") {
		t.Fatalf("empty dir: %s %s", st, detail)
	}
	for _, unit := range install.SystemdUnits {
		if err := os.WriteFile(filepath.Join(dir, unit), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	active := map[string]bool{"lore.service": true, "lore-sync.timer": true}
	st, detail := SystemdCheck(dir, func(u string) bool { return active[u] }).Run(context.Background())
	if st != Warn || detail != "lore-backup.timer not active; run `lore install systemd`" {
		t.Fatalf("inactive timer: %s %s", st, detail)
	}
	active["lore-backup.timer"] = true
	if st, _ := SystemdCheck(dir, func(u string) bool { return active[u] }).Run(context.Background()); st != OK {
		t.Fatalf("all active: %s", st)
	}
}

func TestBackupHint(t *testing.T) {
	if got := BackupHint("darwin", "/Users/u/Library/Logs/lore"); got != "check the io.github.vadimkalaskin.lore.backup agent (~/Library/Logs/lore/backup.err.log)" {
		t.Fatalf("darwin hint changed: %s", got)
	}
	got := BackupHint("linux", "/home/u/.local/state/lore/logs")
	if !strings.Contains(got, "lore-backup.timer") || !strings.Contains(got, "/home/u/.local/state/lore/logs/backup.err.log") {
		t.Fatalf("linux hint: %s", got)
	}
	dir := t.TempDir()
	_, detail := BackupCheckHint(dir, time.Now(), got).Run(context.Background())
	if !strings.Contains(detail, "no dumps") {
		t.Fatalf("missing dumps: %s", detail)
	}
	path := filepath.Join(dir, "lore-20261019.dump")
	if err := os.WriteFile(path, []byte("PGDMP"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, detail := BackupCheckHint(dir, time.Now(), got).Run(context.Background()); !strings.HasSuffix(detail, "; "+got) {
		t.Fatalf("stale dump hint: %s", detail)
	}
}

func TestOllamaInstallHint(t *testing.T) {
	if ollamaInstall("darwin") != "brew install ollama" || !strings.Contains(ollamaInstall("linux"), "ollama.com/install.sh") {
		t.Fatal("unexpected ollama install hints")
	}
}
