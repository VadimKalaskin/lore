package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/api"
	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

func newServeCmd(a *app) *cobra.Command {
	var noWorkers bool
	var batch int
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the daemon: MCP (Streamable HTTP) + REST on the configured loopback address, plus the job queue worker",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if batch < 1 || batch > embed.DefaultBatch {
				return fmt.Errorf("--embed-batch must be between 1 and %d", embed.DefaultBatch)
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			log, closeLog, err := openLog(cfg.LogDir, "lore.log", cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			defer closeLog()

			ctx := cmd.Context()
			pool, err := store.OpenPool(ctx, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer pool.Close()
			cur, latest, err := store.MigrationStatus(ctx, pool)
			if err != nil {
				return err
			}
			if cur < latest {
				return fmt.Errorf("database schema v%d is behind v%d: run `lore migrate` first", cur, latest)
			}
			st := store.New(pool)
			emb := newEmbedder(cfg)
			switch {
			case emb == nil:
				log.Warn("ollama is not configured: search runs full-text only (degraded)")
			case !noWorkers:
				// Embeds new and changed nodes and backfills old ones;
				// pauses (never fails writes) while Ollama is down.
				// Its own client: a failed background batch must not put
				// interactive searches on Ollama cooldown.
				worker := embed.NewWorker(st, newEmbedder(cfg), log.With("component", "embed"))
				worker.SetBatchSize(batch)
				go worker.Run(ctx)
			}
			svc := service.New(st, service.WithEmbedder(emb),
				service.WithExtractor(cfg.Extractor.Type, cfg.Extractor.DailyLimit),
				service.WithReviewer(reviewerInfo(cfg.Reviewer)))
			runProbes(ctx, svc, healthProbes(cfg, emb != nil), log.With("component", "health"))
			if !noWorkers {
				worker, err := newWorker(cfg, svc, log.With("component", "queue"))
				if err != nil {
					return err
				}
				go worker.Run(ctx)
				// The LLM inbox reviewer suggests verdicts for new drafts
				// and, in auto mode, applies confident reject/merge/rescope
				// ones (never approve; ADR-0009).
				if rw := reviewerWorker(cfg, svc, log.With("component", "reviewer")); rw != nil {
					go rw.Run(ctx)
				}
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "lore %s listening on http://%s (MCP at /mcp), logs in %s\n", version, cfg.Listen, cfg.LogDir)
			return api.New(svc, log, version).Serve(ctx, cfg.Listen)
		},
	}
	cmd.Flags().IntVar(&batch, "embed-batch", embed.DefaultBatch, "nodes per background embedding request, 1-16 (lower it on slow hosts)")
	cmd.Flags().BoolVar(&noWorkers, "no-workers", false,
		"serve MCP, REST and UI only, without the embed and job-queue workers (e.g. a second instance next to the launchd daemon)")
	return cmd
}

// reviewerInfo describes the reviewer for the Health screen.
func reviewerInfo(r config.ReviewerConfig) service.ReviewerInfo {
	return service.ReviewerInfo{Kind: r.Type, Model: r.Model, DailyLimit: r.DailyLimit, Mode: r.Mode,
		AutoThreshold: r.AutoThreshold, AutoActions: r.AutoActions}
}

// openLog returns a JSON slog logger writing to dir/name, or to fallback
// (stderr) when dir is "-" or the log directory cannot be created.
func openLog(dir, name string, fallback io.Writer) (*slog.Logger, func(), error) {
	if dir == "-" {
		return slog.New(slog.NewJSONHandler(fallback, nil)), func() {}, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return slog.New(slog.NewJSONHandler(fallback, nil)), func() {}, nil
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("open log: %w", err)
	}
	return slog.New(slog.NewJSONHandler(f, nil)), func() { _ = f.Close() }, nil
}
