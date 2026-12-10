package backup_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/backup"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// Data → backup → empty database → restore → data is back, through the
// container's own pg_dump/pg_restore exactly as `lore backup`/`lore restore` run them.
func TestBackupRestoreRoundTrip(t *testing.T) {
	if env == nil {
		t.Skip("integration test: needs Docker (skipped with -short)")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI not in PATH")
	}
	ctx := context.Background()
	pool, srcURL := env.Fresh(t)
	st := store.New(pool)
	attrs, err := domain.NormalizeAttrs(domain.KindDecision, "Keep backups", nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindDecision, Title: "Keep backups",
		Body: "Daily pg_dump, 14 days.", Status: domain.StatusActive, Attrs: attrs, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Supersede(ctx, a.ID, store.NewNode{Kind: domain.KindDecision, Title: "Keep backups v2",
		Status: domain.StatusActive, Attrs: attrs, CreatedBy: "test"}, "test")
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	res, err := backup.Tool{Container: env.ContainerID(), DatabaseURL: srcURL, Run: backup.ExecRunner}.
		Backup(ctx, dir, time.Now(), 14)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(res.Path) != backup.DailyName(time.Now()) || res.Size == 0 {
		t.Fatalf("backup = %+v", res)
	}

	check := func(url string) {
		t.Helper()
		pool, err := store.OpenPool(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		got, err := store.New(pool).GetNode(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.StatusSuperseded || got.Body != "Daily pg_dump, 14 days." {
			t.Fatalf("restored A = %+v", got)
		}
		hist, err := store.New(pool).History(ctx, a.ID)
		if err != nil || len(hist) != 2 {
			t.Fatalf("restored history = %v, %v", hist, err)
		}
		edges, err := store.New(pool).Edges(ctx, got)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range edges {
			found = found || (e.Type == domain.EdgeSupersedes && e.FromID == b.ID && e.ToID == a.ID)
		}
		if !found {
			t.Fatalf("supersedes edge lost: %+v", edges)
		}
		if cur, latest, err := store.MigrationStatus(ctx, pool); err != nil || cur != latest {
			t.Fatalf("migrations after restore: %d/%d %v", cur, latest, err)
		}
	}

	// Into a clean database (as after `createdb`).
	empty := env.Empty(t)
	tool := backup.Tool{Container: env.ContainerID(), DatabaseURL: empty, Run: backup.ExecRunner}
	if err := tool.Restore(ctx, res.Path); err != nil {
		t.Fatal(err)
	}
	check(empty)

	// Over a database that already has the schema and other data: replaced.
	pool2, otherURL := env.Fresh(t)
	if _, err := store.New(pool2).CreateNode(ctx, store.NewNode{Kind: domain.KindDecision, Title: "Stray",
		Status: domain.StatusActive, Attrs: attrs, CreatedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	pool2.Close()
	tool.DatabaseURL = otherURL
	if err := tool.Restore(ctx, res.Path); err != nil {
		t.Fatal(err)
	}
	check(otherURL)
	p3, err := store.OpenPool(ctx, otherURL)
	if err != nil {
		t.Fatal(err)
	}
	defer p3.Close()
	var n int
	if err := p3.QueryRow(ctx, "SELECT count(*) FROM nodes").Scan(&n); err != nil || n != 2 {
		t.Fatalf("nodes after restore over existing data = %d, %v", n, err)
	}
}
