// Package store is the only package that talks SQL to PostgreSQL.
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPool connects to PostgreSQL and verifies the connection.
func OpenPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database_url: %w", err)
	}
	cfg.ConnConfig.ConnectTimeout = 3 * time.Second
	// Filtered HNSW scans (status, kind) keep scanning the graph until enough
	// rows pass the filter instead of returning a short list (pgvector ≥ 0.8).
	if _, ok := cfg.ConnConfig.RuntimeParams["hnsw.iterative_scan"]; !ok {
		cfg.ConnConfig.RuntimeParams["hnsw.iterative_scan"] = "relaxed_order"
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return pool, nil
}
