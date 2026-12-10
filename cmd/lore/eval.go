package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/eval"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

const defaultEvalFile = "eval/queries.yaml"

// openEvalService opens the service, optionally without the embedder.
func (a *app) openEvalService(cmd *cobra.Command, ftsOnly bool) (*service.Service, func(), error) {
	if !ftsOnly {
		return a.openService(cmd.Context())
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	pool, err := store.OpenPool(cmd.Context(), cfg.DatabaseURL)
	if err != nil {
		return nil, nil, err
	}
	return service.New(store.New(pool)), pool.Close, nil
}

func newEvalCmd(a *app) *cobra.Command {
	var file string
	var ftsOnly, verbose bool
	var minRecall float64
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Search quality on the golden set: recall@k and MRR (S5)",
		Long: `Runs every query of eval/queries.yaml through lore_search and reports
recall@k, MRR@10 and hit@1. Exits 1 when recall is below --min-recall.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			set, err := eval.Load(file)
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openEvalService(cmd, ftsOnly)
			if err != nil {
				return err
			}
			defer closeFn()
			rep, err := eval.Run(cmd.Context(), svc, set)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "RECALL\tRANKS\tPROJECT\tQUERY")
			for _, r := range rep.Results {
				if r.Recall == 1 && r.RR == 1 && !verbose {
					continue
				}
				ranks := make([]string, len(r.Ranks))
				for i, rk := range r.Ranks {
					ranks[i] = fmt.Sprint(rk)
					if rk == 0 {
						ranks[i] = ">50"
					}
				}
				proj := r.Query.Project
				if proj == "" {
					proj = "-"
				}
				fmt.Fprintf(w, "%.2f\t%s\t%s\t%s\n", r.Recall, strings.Join(ranks, ","), proj, r.Query.Query)
				if r.Recall < 1 {
					for i, t := range r.Top {
						fmt.Fprintf(w, "\t\t\t  %d. %s\n", i+1, t)
					}
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(out, "\nqueries: %d  recall@%d: %.3f  MRR@10: %.3f  hit@1: %.3f  degraded: %d\n",
				len(rep.Results), rep.K, rep.Recall, rep.MRR, rep.HitAt1, rep.Degraded)
			if rep.Recall < minRecall {
				return fmt.Errorf("recall@%d %.3f is below %.2f", rep.K, rep.Recall, minRecall)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", defaultEvalFile, "golden query set")
	cmd.Flags().BoolVar(&ftsOnly, "fts-only", false, "evaluate without vectors (degraded mode)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "list every query, not only imperfect ones")
	cmd.Flags().Float64Var(&minRecall, "min-recall", 0.8, "fail below this recall@k (S5)")
	cmd.AddCommand(newEvalContextCmd(a))
	return cmd
}

func newEvalContextCmd(a *app) *cobra.Command {
	var file string
	var rounds, budget int
	var maxP95 time.Duration
	var ftsOnly bool
	var detail string
	cmd := &cobra.Command{
		Use:   "context",
		Short: "lore_context latency and size benchmark (S4: p95 < 300 ms, ≤ max_tokens)",
		Long: `Calls lore_context in-process for every (project, task) pair of the golden set
plus one task-less call per project, --rounds times after a warm-up round.
Exits 1 when p95 ≥ --max-p95 or any bundle exceeds --max-tokens.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			set, err := eval.Load(file)
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openEvalService(cmd, ftsOnly)
			if err != nil {
				return err
			}
			defer closeFn()
			cases := eval.BenchCases(set)
			rep, err := eval.Bench(cmd.Context(), svc, cases, rounds, budget, detail)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "calls: %d (%d cases × %d rounds, detail %s)\nlatency p50 %s  p95 %s  p99 %s  max %s\nlargest bundle: %d tokens of %d; over budget: %d; items per bundle: %.1f\n",
				rep.Calls, len(cases), rounds, detail, ms(rep.P50), ms(rep.P95), ms(rep.P99), ms(rep.Max), rep.MaxTokens, rep.Budget, rep.OverBudget,
				float64(rep.Items)/float64(rep.Calls))
			if rep.P95 >= maxP95 {
				return fmt.Errorf("p95 %s ≥ %s", ms(rep.P95), maxP95)
			}
			if rep.OverBudget > 0 {
				return fmt.Errorf("%d bundles exceed %d tokens", rep.OverBudget, budget)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", defaultEvalFile, "golden query set (tasks and projects)")
	cmd.Flags().IntVar(&rounds, "rounds", 5, "measured rounds")
	cmd.Flags().IntVar(&budget, "max-tokens", service.DefaultContextTokens, "lore_context max_tokens")
	cmd.Flags().DurationVar(&maxP95, "max-p95", 300*time.Millisecond, "fail at or above this p95 (S4)")
	cmd.Flags().BoolVar(&ftsOnly, "fts-only", false, "benchmark without vectors")
	cmd.Flags().StringVar(&detail, "detail", "auto", "lore_context detail: auto, l0 or l1")
	return cmd
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond)) }
