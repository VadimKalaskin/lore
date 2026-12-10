// Package storetest starts a disposable PostgreSQL (pgvector) container for
// integration tests and hands out isolated, fully migrated databases.
package storetest

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/VadimKalaskin/lore/internal/store"
)

const (
	image        = "pgvector/pgvector:pg17"
	templateName = "lore_template"
)

// Env is a running container with a migrated template database.
type Env struct {
	container *tcpostgres.PostgresContainer
	baseURL   string // connection string to the maintenance database
	seq       atomic.Int64
	mu        sync.Mutex // CREATE DATABASE ... TEMPLATE cannot run concurrently
}

// Main is meant to be called from TestMain. It starts the container (unless
// -short is set), runs the tests and tears everything down.
func Main(m *testing.M, env **Env) {
	code := func() int {
		if !flag.Parsed() {
			flag.Parse()
		}
		if testing.Short() {
			return m.Run()
		}
		e, err := start(context.Background())
		if err != nil {
			fmt.Fprintf(os.Stderr, "storetest: cannot start PostgreSQL container (is Docker running?): %v\n", err)
			return 1
		}
		*env = e
		defer e.terminate()
		return m.Run()
	}()
	os.Exit(code)
}

func start(ctx context.Context) (*Env, error) {
	c, err := tcpostgres.Run(ctx, image,
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.WithUsername("lore"),
		tcpostgres.WithPassword("lore"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return nil, fmt.Errorf("run container: %w", err)
	}
	e := &Env{container: c}
	e.baseURL, err = c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		e.terminate()
		return nil, fmt.Errorf("connection string: %w", err)
	}
	if err := e.exec(ctx, "CREATE DATABASE "+templateName); err != nil {
		e.terminate()
		return nil, err
	}
	pool, err := store.OpenPool(ctx, e.urlFor(templateName))
	if err != nil {
		e.terminate()
		return nil, err
	}
	_, err = store.Migrate(ctx, pool)
	pool.Close()
	if err != nil {
		e.terminate()
		return nil, err
	}
	return e, nil
}

func (e *Env) terminate() {
	if e.container != nil {
		_ = testcontainers.TerminateContainer(e.container)
	}
}

func (e *Env) exec(ctx context.Context, sql string) error {
	conn, err := pgx.Connect(ctx, e.baseURL)
	if err != nil {
		return fmt.Errorf("connect maintenance db: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("%s: %w", sql, err)
	}
	return nil
}

func (e *Env) urlFor(db string) string {
	cfg, err := pgx.ParseConfig(e.baseURL)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		cfg.User, cfg.Password, cfg.Host, cfg.Port, db)
}

// Fresh returns a pool to a new, migrated, empty database. It is skipped
// under -short. The database is dropped when the test ends.
func (e *Env) Fresh(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	if e == nil {
		t.Skip("integration test: needs Docker (skipped with -short)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	name := fmt.Sprintf("t_%d_%d", os.Getpid(), e.seq.Add(1))
	e.mu.Lock()
	err := e.exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, templateName))
	e.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	url := e.urlFor(name)
	pool, err := store.OpenPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_ = e.exec(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})
	return pool, url
}

// ContainerID is the Docker id of the PostgreSQL container, for tests that
// run its client tools through `docker exec`.
func (e *Env) ContainerID() string { return e.container.GetContainerID() }

// Empty returns the URL of a new database without migrations (as after
// `createdb`), dropped when the test ends. It is skipped under -short.
func (e *Env) Empty(t testing.TB) string {
	t.Helper()
	if e == nil {
		t.Skip("integration test: needs Docker (skipped with -short)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	name := fmt.Sprintf("e_%d_%d", os.Getpid(), e.seq.Add(1))
	if err := e.exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = e.exec(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})
	return e.urlFor(name)
}
