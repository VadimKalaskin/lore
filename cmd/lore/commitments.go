package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
)

// Quick capture of plans and promises (ADR-0006).

func newPlanCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "plan", Short: "Quick capture of plans"}
	cmd.AddCommand(newPlanAddCmd(a))
	return cmd
}

func newPlanAddCmd(a *app) *cobra.Command {
	var due, project, goal, body, status string
	var steps []string
	var force bool
	cmd := &cobra.Command{
		Use:   `add "<title>"`,
		Short: "Record a plan (active right away; global unless --project)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := parseDue(due, time.Now())
			if err != nil {
				return err
			}
			attrs := domain.PlanAttrs{Goal: goal, Due: d, PlanStatus: status}
			for _, s := range steps {
				attrs.Steps = append(attrs.Steps, domain.PlanStep{Text: s})
			}
			raw, err := json.Marshal(attrs)
			if err != nil {
				return fmt.Errorf("encode attrs: %w", err)
			}
			in := service.WriteInput{
				Kind: string(domain.KindPlan), Title: strings.Join(args, " "), Body: body, Project: project, Attrs: raw, Force: force,
			}
			return a.quickRemember(cmd, in)
		},
	}
	cmd.Flags().StringVar(&due, "due", "", "due date: YYYY-MM-DD, today, tomorrow or +Nd")
	cmd.Flags().StringVar(&project, "project", "", "project slug or absolute path (empty = global)")
	cmd.Flags().StringArrayVar(&steps, "step", nil, "plan step (repeatable)")
	cmd.Flags().StringVar(&goal, "goal", "", "what the plan should achieve")
	cmd.Flags().StringVar(&body, "body", "", "markdown details")
	cmd.Flags().StringVar(&status, "status", "active", "plan_status: idea, active, paused, done, dropped")
	cmd.Flags().BoolVar(&force, "force", false, "create even if a similar plan exists")
	return cmd
}

func newPromiseCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "promise", Short: "Quick capture of commitments: what I promised and what I was promised"}
	cmd.AddCommand(newPromiseAddCmd(a), newPromiseDoneCmd(a), newPromiseListCmd(a))
	return cmd
}

func newPromiseAddCmd(a *app) *cobra.Command {
	var to, due, project, body, origin string
	var owedToMe, force bool
	cmd := &cobra.Command{
		Use:   `add "<what>" --to "<whom>"`,
		Short: "Record a promise (I owe it by default; --owed-to-me for one made to me)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := parseDue(due, time.Now())
			if err != nil {
				return err
			}
			attrs := domain.CommitmentAttrs{Counterparty: to, Due: d, Direction: domain.DirectionIOwe, Origin: origin}
			if owedToMe {
				attrs.Direction = domain.DirectionOwedToMe
			}
			raw, err := json.Marshal(attrs)
			if err != nil {
				return fmt.Errorf("encode attrs: %w", err)
			}
			in := service.WriteInput{
				Kind: string(domain.KindCommitment), Title: strings.Join(args, " "), Body: body, Project: project, Attrs: raw, Force: force,
			}
			return a.quickRemember(cmd, in)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "counterparty: to whom I promised (or who promised me with --owed-to-me)")
	cmd.Flags().StringVar(&due, "due", "", "due date: YYYY-MM-DD, today, tomorrow or +Nd")
	cmd.Flags().BoolVar(&owedToMe, "owed-to-me", false, "the promise was made to me")
	cmd.Flags().StringVar(&project, "project", "", "project slug or absolute path (empty = global)")
	cmd.Flags().StringVar(&body, "body", "", "markdown details")
	cmd.Flags().StringVar(&origin, "origin", "manual", "where it was promised: manual, session, call or chat")
	cmd.Flags().BoolVar(&force, "force", false, "create even if a similar promise exists")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

func newPromiseDoneCmd(a *app) *cobra.Command {
	var cancel bool
	cmd := &cobra.Command{
		Use:   "done ID",
		Short: "Mark a promise done (or cancelled with --cancel)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return fmt.Errorf("id %q is not a UUID; see lore promise list", args[0])
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			v, err := svc.Get(cmd.Context(), id, false, false)
			if err != nil {
				return err
			}
			if v.Node.Kind != domain.KindCommitment {
				return fmt.Errorf("%s is a %s, not a promise", id, v.Node.Kind)
			}
			status, reason := domain.CommitmentDone, "promise done"
			if cancel {
				status, reason = domain.CommitmentCanceled, "promise cancelled"
			}
			patch := json.RawMessage(fmt.Sprintf(`{"commitment_status":%q}`, status))
			n, err := svc.Update(cmd.Context(), id, service.Patch{Attrs: patch}, reason, service.ActorUser)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s (%s)\n", status, n.Title, n.ID)
			return nil
		},
	}
	cmd.Flags().BoolVar(&cancel, "cancel", false, "mark cancelled instead of done")
	return cmd
}

func newPromiseListCmd(a *app) *cobra.Command {
	var overdue, open, all, owedToMe, mine, asJSON bool
	var to, project string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List promises (open by default, overdue first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in := service.CommitmentsInput{Counterparty: to, Project: project, Limit: 500}
			switch {
			case overdue:
				in.Status = service.CommitmentFilterOverdue
			case all:
				in.Status = service.CommitmentFilterAll
			case open:
				in.Status = domain.CommitmentOpen
			}
			switch {
			case owedToMe && mine:
				return fmt.Errorf("--owed-to-me and --mine exclude each other")
			case owedToMe:
				in.Direction = domain.DirectionOwedToMe
			case mine:
				in.Direction = domain.DirectionIOwe
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := svc.Commitments(cmd.Context(), in)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			return printCommitments(cmd.OutOrStdout(), res)
		},
	}
	cmd.Flags().BoolVar(&overdue, "overdue", false, "only open promises past their due date")
	cmd.Flags().BoolVar(&open, "open", false, "only open promises (default)")
	cmd.Flags().BoolVar(&all, "all", false, "open, done and cancelled")
	cmd.MarkFlagsMutuallyExclusive("overdue", "open", "all")
	cmd.Flags().BoolVar(&mine, "mine", false, "only what I promised (i_owe)")
	cmd.Flags().BoolVar(&owedToMe, "owed-to-me", false, "only what was promised to me")
	cmd.Flags().StringVar(&to, "to", "", "filter by counterparty (substring)")
	cmd.Flags().StringVar(&project, "project", "", "project slug or path (plus global promises)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// quickRemember writes a node as the user and prints its id, or the
// duplicate candidates with a hint to use --force.
func (a *app) quickRemember(cmd *cobra.Command, in service.WriteInput) error {
	svc, closeFn, err := a.openService(cmd.Context())
	if err != nil {
		return err
	}
	defer closeFn()
	res, err := svc.Remember(cmd.Context(), in, service.ActorUser)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(res.DuplicateCandidates) > 0 {
		fmt.Fprintln(out, "Similar nodes already exist; nothing written:")
		for _, c := range res.DuplicateCandidates {
			fmt.Fprintf(out, "  %s  %s\n", c.ID, c.Title)
		}
		return fmt.Errorf("duplicate candidates found; rerun with --force to create anyway")
	}
	fmt.Fprintf(out, "%s %s: %s\n", in.Kind, res.Status, res.ID)
	return nil
}

func printCommitments(w io.Writer, res service.CommitmentsResult) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tDUE\tDIRECTION\tCOUNTERPARTY\tTITLE\tID")
	for _, it := range res.Items {
		status := it.CommitmentStatus
		if it.Overdue {
			status = "OVERDUE"
		}
		due := "-"
		if it.Due != nil {
			due = *it.Due
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", status, due, it.Direction, it.Counterparty, it.Title, it.ID)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if res.Total > len(res.Items) {
		fmt.Fprintf(w, "… %d more\n", res.Total-len(res.Items))
	}
	return nil
}

// parseDue accepts YYYY-MM-DD, today, tomorrow or +Nd and returns a date
// (empty input stays empty).
func parseDue(s string, now time.Time) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "":
		return "", nil
	case s == "today":
		return now.Format(time.DateOnly), nil
	case s == "tomorrow":
		return now.AddDate(0, 0, 1).Format(time.DateOnly), nil
	case strings.HasPrefix(s, "+") && strings.HasSuffix(s, "d"):
		n, err := strconv.Atoi(s[1 : len(s)-1])
		if err != nil || n < 0 {
			return "", fmt.Errorf("--due %q: want +Nd with N ≥ 0", s)
		}
		return now.AddDate(0, 0, n).Format(time.DateOnly), nil
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return "", fmt.Errorf("--due %q: want YYYY-MM-DD, today, tomorrow or +Nd", s)
	}
	return s, nil
}
