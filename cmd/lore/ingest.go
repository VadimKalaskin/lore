package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/ingest"
	"github.com/VadimKalaskin/lore/internal/ingest/git"
	"github.com/VadimKalaskin/lore/internal/ingest/session"
	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
)

// defaultGitBackfill limits the first sync of a repository to recent
// history.
const defaultGitBackfill = "180d"

func newSyncCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "sync", Short: "Incremental, read-only sync of external sources"}
	var project, since string
	var relink bool
	gitCmd := &cobra.Command{
		Use:   "git",
		Short: "Import new commits of every registered repository (git log --all from the cursor; never fetches)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			backfill, err := parseSince(since, time.Now())
			if err != nil {
				return err
			}
			tickets, err := git.NewTicketMatcher(cfg.TicketPatterns)
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			if relink {
				res, err := git.Relink(cmd.Context(), svc.Store(), tickets)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "relink: %d commits scanned, %d gained tickets (%d links, %d new tickets)\n",
					res.Scanned, res.Commits, res.Links, res.Tickets)
				return nil
			}
			ps, err := svc.Store().Projects(cmd.Context())
			if err != nil {
				return err
			}
			opts := git.Options{Tickets: tickets, Since: backfill, Redactor: redact.New()}
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			total, failed := 0, 0
			found := project == ""
			for _, p := range ps {
				var at domain.ProjectAttrs
				_ = json.Unmarshal(p.Attrs, &at)
				if project != "" && at.Slug != project {
					continue
				}
				found = true
				for _, repo := range at.Paths {
					if !git.IsRepo(cmd.Context(), repo) {
						continue
					}
					res, err := git.Sync(cmd.Context(), svc.Store(), p, repo, opts)
					if err != nil {
						failed++
						fmt.Fprintf(errOut, "%s: %v\n", repo, err)
						continue
					}
					total += res.New
					if res.New > 0 || res.First {
						fmt.Fprintf(out, "%-24s %4d new (%d merges, %d new tickets)%s\n", at.Slug, res.New, res.Merges, res.Tickets,
							map[bool]string{true: " · first sync", false: ""}[res.First])
					}
				}
			}
			if !found {
				return fmt.Errorf("unknown project %q (see lore projects list)", project)
			}
			fmt.Fprintf(out, "git: %d new commits\n", total)
			if failed > 0 {
				return fmt.Errorf("%d repositories failed", failed)
			}
			return nil
		},
	}
	gitCmd.Flags().StringVar(&project, "project", "", "only this project slug")
	gitCmd.Flags().BoolVar(&relink, "relink-tickets", false,
		"instead of syncing, re-read ticket keys of stored commits with the current ticket_patterns and add missing links")
	gitCmd.Flags().StringVar(&since, "since", defaultGitBackfill, `history window of a repository's first sync: Nd, YYYY-MM-DD or "all"`)
	cmd.AddCommand(gitCmd)
	return cmd
}

// parseSince parses "180d", "2026-01-01" or "all" (zero time).
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "" || s == "all":
		return time.Time{}, nil
	case strings.HasSuffix(s, "d"):
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return time.Time{}, fmt.Errorf("--since %q: want Nd, YYYY-MM-DD or all", s)
		}
		return now.AddDate(0, 0, -n), nil
	}
	t, err := time.ParseInLocation(time.DateOnly, s, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since %q: want Nd, YYYY-MM-DD or all", s)
	}
	return t, nil
}

// newWorker builds the queue worker with every P4 handler: session and
// document extraction under the shared daily budget, plus the hook spool.
func newWorker(cfg config.Config, svc *service.Service, log *slog.Logger) (*queue.Worker, error) {
	ex, err := extract.New(cfg.Extractor)
	if err != nil {
		return nil, err
	}
	extraction := &ingest.Extraction{Svc: svc, Extractor: ex, DailyLimit: cfg.Extractor.DailyLimit, Log: log}
	sessions := &session.Handler{Extraction: extraction, Redactor: redact.New(), MinTurns: cfg.Extractor.MinSessionTurns, Log: log}
	w := queue.New(svc.Store(), log)
	// Sessions first: they are the only copy of what was decided.
	w.Handle(queue.TypeExtractSession, sessions.Handle)
	w.Handle(queue.TypeImportDoc, extraction.HandleDoc)
	if dir, err := session.SpoolDir(); err == nil {
		w.OnPoll(func(ctx context.Context) {
			if n, err := session.DrainSpool(ctx, svc.Store(), dir); err != nil {
				log.Warn("drain hook spool", "err", err.Error())
			} else if n > 0 {
				log.Info("drained hook spool", "jobs", n)
			}
		})
	}
	return w, nil
}

func newQueueCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "queue", Short: "Background job queue (extraction of sessions and documents)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "run",
		Short: "Process every ready job now and exit (the daemon does this continuously)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			w, err := newWorker(cfg, svc, log)
			if err != nil {
				return err
			}
			n, err := w.Drain(cmd.Context())
			fmt.Fprintf(cmd.OutOrStdout(), "queue: %d jobs processed\n", n)
			return err
		},
	}, &cobra.Command{
		Use:   "status",
		Short: "Show job counts by type and status, and the review queue size",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			rows, err := svc.Store().Q().CountJobsByStatus(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, r := range rows {
				fmt.Fprintf(out, "%-16s %-8s %d\n", r.Type, r.Status, r.N)
			}
			n, err := svc.Store().CountDrafts(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "review queue: %d drafts\n", n)
			return nil
		},
	}, newQueueFailedCmd(a), newQueueRetryCmd(a), newQueuePurgeCmd(a))
	return cmd
}

func newQueueFailedCmd(a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "failed",
		Short: "List failed jobs with their last error",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			rows, err := svc.Store().FailedJobs(cmd.Context(), limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(rows) == 0 {
				fmt.Fprintln(out, "no failed jobs")
				return nil
			}
			for _, r := range rows {
				fmt.Fprintf(out, "%-6d %-16s %s  attempts=%d  %s\n", r.ID, r.Type, r.UpdatedAt.Format("2006-01-02 15:04"),
					r.Attempts, strings.Join(strings.Fields(r.LastError), " "))
			}
			fmt.Fprintln(out, "\nretry: lore queue retry [id…] · forget: lore queue purge [id…]")
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 100, "at most this many jobs")
	return cmd
}

func newQueueRetryCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "retry [id…]",
		Short: "Re-queue failed jobs (all of them without ids) with a fresh attempt budget",
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := jobIDs(args)
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := svc.Store().RetryFailedJobs(cmd.Context(), ids)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "re-queued %d failed jobs; the daemon picks them up within seconds\n", n)
			return nil
		},
	}
}

func newQueuePurgeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "purge [id…]",
		Short: "Forget failed jobs (all of them without ids); sources and drafts are kept",
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := jobIDs(args)
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := svc.Store().DeleteFailedJobs(cmd.Context(), ids)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "forgot %d failed jobs\n", n)
			return nil
		},
	}
}

func jobIDs(args []string) ([]int64, error) {
	ids := make([]int64, 0, len(args))
	for _, s := range args {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("job id %q is not a positive number", s)
		}
		ids = append(ids, id)
	}
	return ids, nil
}
