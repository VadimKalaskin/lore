package store_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
	"github.com/VadimKalaskin/lore/migrations"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func TestMigrateIsIdempotent(t *testing.T) {
	pool, _ := env.Fresh(t)
	ctx := context.Background()

	res, err := store.Migrate(ctx, pool)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("template is already migrated, got %d new migrations", len(res))
	}
	cur, latest, err := store.MigrationStatus(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if cur != latest || cur == 0 {
		t.Fatalf("version %d, latest %d", cur, latest)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_extension WHERE extname IN ('vector','pg_trgm')").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("extensions installed: %d", n)
	}
}

// TestCommitmentMigrationRoundTrip rolls 00004 back and forward: down drops
// commitments (and their versions) and restores the old kind constraint.
func TestCommitmentMigrationRoundTrip(t *testing.T) {
	pool, _ := env.Fresh(t)
	ctx := context.Background()
	st := store.New(pool)
	n, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindCommitment, Title: "Send the report", CreatedBy: "user",
		Attrs: json.RawMessage(`{"direction":"i_owe","counterparty":"Aidos","commitment_status":"open","origin":"manual"}`)})
	if err != nil {
		t.Fatalf("create commitment: %v", err)
	}
	if n.Summary != "Aidos — Send the report" {
		t.Fatalf("summary = %q", n.Summary)
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 3); err != nil {
		t.Fatalf("down to 3: %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM node_versions WHERE node_id = $1", n.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("versions left after down: %d %v", count, err)
	}
	if _, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindCommitment, Title: "x", CreatedBy: "user",
		Attrs: json.RawMessage(`{"counterparty":"A"}`)}); err == nil {
		t.Fatal("kind commitment must be rejected at version 3")
	}
	if _, err := store.Migrate(ctx, pool); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if _, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindCommitment, Title: "y", CreatedBy: "user",
		Attrs: json.RawMessage(`{"counterparty":"A"}`)}); err != nil {
		t.Fatalf("after up: %v", err)
	}
}
