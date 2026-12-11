package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/review"
	"github.com/VadimKalaskin/lore/internal/reviewer"
	"github.com/VadimKalaskin/lore/internal/service"
)

func newReviewCmd(a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "review",
		Short: "Review drafts in the terminal: approve / edit ($EDITOR) / reject / merge-into / accept the reviewer's suggestion",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			r := &review.Reviewer{Svc: svc, In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), Limit: limit}
			st, err := r.Run(cmd.Context())
			fmt.Fprintln(cmd.OutOrStdout(), st)
			return err
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "drafts per session")
	cmd.AddCommand(newReviewSuggestCmd(a), newReviewAutoCmd(a), newReviewEvalCmd(a))
	return cmd
}

// openReviewer opens the service and the configured LLM reviewer.
func (a *app) openReviewer(ctx context.Context) (*reviewer.Worker, func(), error) {
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	if !cfg.Reviewer.Enabled() {
		return nil, nil, errors.New("the reviewer is disabled (reviewer.type: noop); see docs/reviewer.md")
	}
	svc, closeFn, err := a.openService(ctx)
	if err != nil {
		return nil, nil, err
	}
	rev, err := a.newReviewer(svc, cfg.Reviewer)
	if err != nil {
		closeFn()
		return nil, nil, err
	}
	return &reviewer.Worker{Reviewer: rev, Cfg: cfg.Reviewer}, closeFn, nil
}

// newReviewer builds the reviewer; tests replace the model via a.reviewLLM.
func (a *app) newReviewer(svc *service.Service, cfg config.ReviewerConfig) (*reviewer.Reviewer, error) {
	if a.reviewLLM != nil {
		return &reviewer.Reviewer{Svc: svc, LLM: a.reviewLLM, Model: cfg.Model}, nil
	}
	return reviewer.New(svc, cfg)
}

func newReviewSuggestCmd(a *app) *cobra.Command {
	var limit int
	var draft string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "suggest",
		Short: "Ask the LLM reviewer for verdicts on drafts without one now (oldest first) and print them",
		Long: `Judges drafts that have no suggestion yet (or exactly --draft, replacing its
suggestion) within reviewer.daily_limit and stores the suggestions. Nothing is
approved, rejected or merged: apply suggestions in the inbox, in lore review,
or with lore review auto. --dry-run prints verdicts without storing them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, closeFn, err := a.openReviewer(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			opt := reviewer.SuggestOptions{Limit: limit, DryRun: dryRun}
			if draft != "" {
				id, err := uuid.Parse(draft)
				if err != nil {
					return fmt.Errorf("--draft %q is not a UUID", draft)
				}
				dv, err := w.Reviewer.Svc.Draft(cmd.Context(), id)
				if err != nil {
					return err
				}
				opt.Drafts = []domain.Node{dv.Node}
			}
			out := cmd.OutOrStdout()
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "DRAFT\tKIND\tVERDICT\tCONF\tTITLE\tREASON")
			opt.OnResult = func(r reviewer.SuggestResult) {
				if r.Err != nil {
					fmt.Fprintf(tw, "%s\t%s\terror\t-\t%s\t%s\n", short(r.Draft.ID), r.Draft.Kind, clip(r.Draft.Title, 50), clip(r.Err.Error(), 100))
				} else {
					sg := r.Suggestion
					fmt.Fprintf(tw, "%s\t%s\t%s\t%.2f\t%s\t%s\n", short(r.Draft.ID), r.Draft.Kind, verdictLabel(sg), sg.Confidence,
						clip(r.Draft.Title, 50), clip(sg.Reason, 100))
				}
				_ = tw.Flush()
			}
			st, err := w.Suggest(cmd.Context(), opt)
			_ = tw.Flush()
			note := ""
			if dryRun {
				note = " (dry run: nothing stored)"
			}
			fmt.Fprintf(out, "judged %d, failed %d%s\n", st.Judged, st.Failed, note)
			if errors.Is(err, reviewer.ErrBudget) {
				fmt.Fprintf(out, "stopped: %v\n", err)
				return nil
			}
			return err
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 10, "drafts to judge")
	cmd.Flags().StringVar(&draft, "draft", "", "judge only this draft id (replaces its suggestion)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print verdicts without storing them or using the daily budget")
	return cmd
}

func verdictLabel(sg service.NewSuggestion) string {
	switch {
	case sg.MergeInto != nil:
		return "merge→" + short(*sg.MergeInto)
	case sg.RescopeTo != nil:
		return "rescope→" + *sg.RescopeTo
	case sg.Patch != nil:
		return sg.Verdict + "+patch"
	}
	return sg.Verdict
}

func newReviewAutoCmd(a *app) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "auto",
		Short: "Apply eligible reviewer suggestions once: reject / merge / rescope at or above reviewer.auto_threshold (never approve)",
		Long: `Applies stored suggestions whose verdict is in reviewer.auto_actions and whose
confidence reaches reviewer.auto_threshold, as the actor reviewer:<model>
with reasons prefixed "auto-review: ". It works in either reviewer.mode;
approve is never applied automatically. Every action can be undone in the
inbox (Undo) or with POST /api/v1/drafts/{id}/reopen.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			w, closeFn, err := a.openReviewer(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := w.Auto(cmd.Context(), limit)
			out := cmd.OutOrStdout()
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "DRAFT\tVERDICT\tCONF\tRESULT")
			applied, skipped, failed := 0, 0, 0
			for _, r := range res {
				result := "applied"
				switch {
				case r.Err != nil:
					result, failed = "error: "+clip(r.Err.Error(), 100), failed+1
				case !r.Applied:
					result, skipped = "skipped: "+r.Skipped, skipped+1
				default:
					applied++
				}
				fmt.Fprintf(tw, "%s\t%s\t%.2f\t%s\n", r.DraftID[:8], r.Verdict, r.Confidence, result)
			}
			_ = tw.Flush()
			fmt.Fprintf(out, "applied %d, skipped %d, failed %d (threshold %.2f, actions %s)\n",
				applied, skipped, failed, w.Cfg.AutoThreshold, strings.Join(w.Cfg.AutoActions, ", "))
			return err
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 0, "suggestions to consider (0 = all open ones, up to 200)")
	return cmd
}

func newReviewEvalCmd(a *app) *cobra.Command {
	var limit int
	var since string
	var asJSON bool
	var seed uint64
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Replay the reviewer on past human decisions (read-only) and report accuracy and precision per threshold",
		Long: `Takes a balanced sample of closed drafts (approved, rejected, merged; the label
comes from the review history), asks the reviewer for each one with the graph
and decision history as they were when the draft was created (the draft and
anything newer are hidden), and compares the verdict with the human outcome.
Prints the confusion matrix, accuracy per verdict, precision of reject and
merge at confidence 0.7 / 0.8 / 0.9 / 0.95 and coverage, to choose
reviewer.auto_threshold. It writes nothing (no suggestions, no budget
counter) and works on a database without the review_suggestions table.
Every draft costs one model call.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			from, err := parseSince(since, time.Now())
			if err != nil {
				return err
			}
			w, closeFn, err := a.openReviewer(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			errOut := cmd.ErrOrStderr()
			rep, err := reviewer.Eval(cmd.Context(), w.Reviewer, reviewer.EvalOptions{
				Limit: limit, Since: from, Seed: seed,
				OnCase: func(i, n int, c reviewer.EvalCase) {
					mark := "✗"
					if c.Predicted == c.Human {
						mark = "✓"
					}
					fmt.Fprintf(errOut, "[%d/%d] %s human=%-7s predicted=%-11s %.2f %5.1fs %s\n", i, n, mark, c.Human, c.Predicted,
						c.Confidence, c.Seconds, clip(c.Title, 60))
				},
			})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), rep)
			}
			printEval(cmd.OutOrStdout(), rep, w.Cfg)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 60, "drafts to replay (one model call each)")
	cmd.Flags().StringVar(&since, "since", "", "only drafts created since: Nd or YYYY-MM-DD (default: all)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the full report (cases and metrics) as JSON")
	cmd.Flags().Uint64Var(&seed, "seed", 1, "sample seed: the same seed replays the same drafts")
	return cmd
}

func printEval(out io.Writer, rep reviewer.EvalReport, cfg config.ReviewerConfig) {
	fmt.Fprintf(out, "\nclosed drafts available: approve %d, reject %d, merge %d; replayed %d\n\n",
		rep.Pool["approve"], rep.Pool["reject"], rep.Pool["merge"], len(rep.Cases))
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', tabwriter.AlignRight)
	fmt.Fprint(tw, "human \\ predicted\t")
	for _, c := range reviewer.PredictedColumns {
		fmt.Fprintf(tw, "%s\t", c)
	}
	fmt.Fprintln(tw, "recall\t")
	for _, h := range reviewer.HumanOutcomes {
		fmt.Fprintf(tw, "%s\t", h)
		for _, c := range reviewer.PredictedColumns {
			fmt.Fprintf(tw, "%d\t", rep.Matrix[h][c])
		}
		fmt.Fprintf(tw, "%.2f\t\n", rep.PerHuman[h])
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "\naccuracy %.3f · coverage %.3f (decisive verdicts) · errors %d\n", rep.Accuracy, rep.Coverage, rep.Errors)
	fmt.Fprint(out, "precision per predicted verdict:")
	for _, v := range []string{"approve", "reject", "merge"} {
		if p, ok := rep.Precision[v]; ok {
			fmt.Fprintf(out, " %s %.2f", v, p)
		}
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "\nauto-eligible precision (verdict at or above the threshold):")
	tw = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "THRESHOLD\tVERDICT\tPREDICTED\tCORRECT\tPRECISION\tWRONG(APPROVED)\tCOVERAGE")
	for _, t := range rep.Thresholds {
		prec := "-"
		if t.Predicted > 0 {
			prec = fmt.Sprintf("%.2f", t.Precision)
		}
		fmt.Fprintf(tw, "%.2f\t%s\t%d\t%d\t%s\t%d\t%.2f\n", t.Threshold, t.Verdict, t.Predicted, t.Correct, prec, t.WrongApproved, t.Coverage)
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "\ncurrent reviewer.auto_threshold %.2f, auto_actions %s\n", cfg.AutoThreshold, strings.Join(cfg.AutoActions, ", "))
	fmt.Fprintln(out, "WRONG(APPROVED) counts drafts the owner approved that auto mode would have closed; pick the lowest threshold where it is 0.")
}

func short(id uuid.UUID) string { return id.String()[:8] }

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// reviewerWorker starts the daemon's reviewer loop when enabled.
func reviewerWorker(cfg config.Config, svc *service.Service, log *slog.Logger) *reviewer.Worker {
	if !cfg.Reviewer.Enabled() {
		return nil
	}
	rev, err := reviewer.New(svc, cfg.Reviewer)
	if err != nil {
		log.Warn("reviewer disabled", "err", err.Error())
		return nil
	}
	return &reviewer.Worker{Reviewer: rev, Cfg: cfg.Reviewer, Log: log}
}
