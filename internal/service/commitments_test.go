package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/service"
)

// p7Now is the fixed clock of the commitment tests: Monday 2026-10-19.
var p7Now = time.Date(2026, 10, 19, 10, 0, 0, 0, time.Local)

func promise(t *testing.T, svc *service.Service, title, to, due, direction, project string) uuid.UUID {
	t.Helper()
	attrs, _ := json.Marshal(map[string]string{"counterparty": to, "due": due, "direction": direction})
	return remember(t, svc, service.WriteInput{Kind: "commitment", Title: title, Project: project, Attrs: attrs, Force: true})
}

func titles(items []service.CommitmentItem) string {
	s := make([]string, len(items))
	for i, it := range items {
		s[i] = it.Title
	}
	return strings.Join(s, ", ")
}

func TestCommitmentsListAndFilters(t *testing.T) {
	w := newWorld(t, service.WithClock(func() time.Time { return p7Now }))
	ctx := context.Background()
	report := promise(t, w.svc, "Send the Q3 report", "Alice", "2026-10-16", "i_owe", "")
	promise(t, w.svc, "Review the gateway PR", "Bob", "2026-10-21", "i_owe", "be")
	promise(t, w.svc, "Share the API keys", "Bob", "2026-10-15", "owed_to_me", "")
	promise(t, w.svc, "Call back about the offer", "HR", "", "i_owe", "")
	promise(t, w.svc, "Fix mobile push", "Carol", "2026-11-30", "i_owe", "mobile")

	n, _ := w.svc.Store().GetNode(ctx, report)
	if n.Summary != "Alice — Send the Q3 report — 2026-10-16" || n.ProjectID != nil {
		t.Fatalf("summary %q project %v", n.Summary, n.ProjectID)
	}

	list := func(in service.CommitmentsInput) service.CommitmentsResult {
		t.Helper()
		res, err := w.svc.Commitments(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// Open by default: overdue first, then by due, no due last.
	if got := titles(list(service.CommitmentsInput{}).Items); got !=
		"Share the API keys, Send the Q3 report, Review the gateway PR, Fix mobile push, Call back about the offer" {
		t.Fatalf("open = %s", got)
	}
	if got := titles(list(service.CommitmentsInput{Status: "overdue", Direction: "i_owe"}).Items); got != "Send the Q3 report" {
		t.Fatalf("overdue i_owe = %s", got)
	}
	if got := titles(list(service.CommitmentsInput{Counterparty: "bo"}).Items); got != "Share the API keys, Review the gateway PR" {
		t.Fatalf("counterparty = %s", got)
	}
	if got := titles(list(service.CommitmentsInput{DueBefore: "2026-10-21"}).Items); got != "Share the API keys, Send the Q3 report, Review the gateway PR" {
		t.Fatalf("due_before = %s", got)
	}
	// Project: its own plus global, not other projects.
	if got := titles(list(service.CommitmentsInput{Project: "be"}).Items); strings.Contains(got, "mobile push") || !strings.Contains(got, "gateway PR") {
		t.Fatalf("project be = %s", got)
	}
	if res := list(service.CommitmentsInput{Limit: 2}); len(res.Items) != 2 || res.Total != 5 {
		t.Fatalf("limit: %d items, total %d", len(res.Items), res.Total)
	}
	for _, bad := range []service.CommitmentsInput{{Status: "late"}, {Direction: "mine"}, {DueBefore: "friday"}, {Limit: 501}} {
		if _, err := w.svc.Commitments(ctx, bad); !errors.Is(err, service.ErrInvalid) {
			t.Fatalf("%+v: err = %v", bad, err)
		}
	}

	// The board's overdue count ignores status and limit (tab badge).
	if b, err := w.svc.CommitmentBoard(ctx, service.CommitmentsInput{Status: "done", Limit: 1}); err != nil || b.Overdue != 2 {
		t.Fatalf("badge overdue = %d, %v", b.Overdue, err)
	}

	// Done: done_at is stamped, the item leaves the open list and is not overdue.
	done := `{"commitment_status":"done"}`
	upd, err := w.svc.Update(ctx, report, service.Patch{Attrs: json.RawMessage(done)}, "done", service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		DoneAt string `json:"done_at"`
	}
	_ = json.Unmarshal(upd.Attrs, &a)
	if at, err := time.Parse(time.RFC3339, a.DoneAt); err != nil || !at.Equal(p7Now) {
		t.Fatalf("done_at not stamped: %s", upd.Attrs)
	}
	if got := titles(list(service.CommitmentsInput{Status: "done"}).Items); got != "Send the Q3 report" {
		t.Fatalf("done = %s", got)
	}
	if res := list(service.CommitmentsInput{Status: "overdue"}); res.Total != 1 {
		t.Fatalf("overdue after done = %s", titles(res.Items))
	}

	board, err := w.svc.CommitmentBoard(ctx, service.CommitmentsInput{})
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{}
	for _, g := range board.Groups {
		groups[g.Group] = titles(g.Items)
	}
	want := map[string]string{
		"overdue": "Share the API keys", "this_week": "Review the gateway PR", "later": "Fix mobile push",
		"no_due": "Call back about the offer", "done": "Send the Q3 report",
	}
	if fmt.Sprint(groups) != fmt.Sprint(want) || board.Overdue != 1 {
		t.Fatalf("groups = %v overdue %d", groups, board.Overdue)
	}
	if got := strings.Join(board.Counterparties, ","); got != "Bob,Alice,Carol,HR" {
		t.Fatalf("counterparties = %s", got)
	}
}

func TestContextCommitmentReminders(t *testing.T) {
	w := newWorld(t, service.WithClock(func() time.Time { return p7Now }))
	ctx := context.Background()
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Prefix commits with ACME-xxx", Project: "be",
		Attrs: json.RawMessage(`{"category":"commit_style","enforcement":"must"}`)})

	empty, _ := w.svc.SessionContext(ctx, w.mobDir)
	if empty.Markdown != "" {
		t.Fatalf("no reminders and no rules must give an empty session bundle:\n%s", empty.Markdown)
	}

	promise(t, w.svc, "Send the Q3 report", "Alice", "2026-10-16", "i_owe", "")
	promise(t, w.svc, "Review the gateway PR", "Bob", "2026-10-22", "i_owe", "be")
	promise(t, w.svc, "Too far away", "Bob", "2026-10-23", "i_owe", "")
	promise(t, w.svc, "Owed to me, not mine", "Bob", "2026-10-15", "owed_to_me", "")
	promise(t, w.svc, "No due date", "HR", "", "i_owe", "")
	promise(t, w.svc, "Other project only", "Carol", "2026-10-19", "i_owe", "mobile")

	res, err := w.svc.Context(ctx, service.ContextInput{Project: "be"})
	if err != nil {
		t.Fatal(err)
	}
	md := res.Markdown
	block := md[strings.Index(md, "## My commitments"):]
	for _, want := range []string{"[OVERDUE] Alice — Send the Q3 report — 2026-10-16", "[due soon] Bob — Review the gateway PR — 2026-10-22"} {
		if !strings.Contains(block, want) {
			t.Fatalf("missing %q:\n%s", want, md)
		}
	}
	for _, not := range []string{"Too far away", "Owed to me", "No due date", "Other project only"} {
		if strings.Contains(md, not) {
			t.Fatalf("%q must not be reminded:\n%s", not, md)
		}
	}
	// Reminders come after the rest of the bundle.
	if strings.Index(md, "## My commitments") < strings.Index(md, "## Conventions — must") {
		t.Fatalf("reminders must be at the end:\n%s", md)
	}

	// SessionStart gets the same block; in mobile the mobile one shows up.
	sess, _ := w.svc.SessionContext(ctx, w.mobDir)
	if !strings.Contains(sess.Markdown, "[due today] Carol — Other project only") || !strings.Contains(sess.Markdown, "Send the Q3 report") {
		t.Fatalf("session bundle:\n%s", sess.Markdown)
	}

	// At most five lines, the rest summarised.
	for i := range 5 {
		promise(t, w.svc, fmt.Sprintf("Extra overdue %d", i), "Team", "2026-10-1"+fmt.Sprint(i), "i_owe", "")
	}
	res, _ = w.svc.Context(ctx, service.ContextInput{Project: "be"})
	block = res.Markdown[strings.Index(res.Markdown, "## My commitments"):]
	if c := strings.Count(block, "\n- ["); c != 5 || !strings.Contains(block, "- … 2 more due soon or overdue (lore_commitments).") {
		t.Fatalf("want 5 lines + summary:\n%s", block)
	}
}

func TestContextCommitmentRemindersBudget(t *testing.T) {
	w := newWorld(t, service.WithClock(func() time.Time { return p7Now }))
	ctx := context.Background()
	for i := range 6 {
		remember(t, w.svc, service.WriteInput{Kind: "convention", Title: fmt.Sprintf("Must rule number %d keeps the build reproducible", i),
			Project: "be", Attrs: json.RawMessage(fmt.Sprintf(`{"category":"tooling","enforcement":"must","key":"k%d"}`, i)), Force: true})
	}
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Prefer small pull requests", Project: "be",
		Attrs: json.RawMessage(`{"category":"review","enforcement":"should"}`)})
	promise(t, w.svc, "Send the Q3 report", "Alice", "2026-10-16", "i_owe", "")

	full, _ := w.svc.Context(ctx, service.ContextInput{Project: "be"})
	if !strings.Contains(full.Markdown, "Send the Q3 report") || !strings.Contains(full.Markdown, "Prefer small pull requests") {
		t.Fatalf("full bundle:\n%s", full.Markdown)
	}
	// Squeeze the budget: rules above their share of the budget go first
	// (should before must, ADR-0010), then the reminder; must-rules stay.
	var trimmed service.ContextResult
	for budget := full.Tokens - 1; budget > 0; budget-- {
		trimmed, _ = w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: budget})
		if !strings.Contains(trimmed.Markdown, "Alice — Send") {
			break
		}
		if strings.Count(trimmed.Markdown, "Must rule number") != 6 {
			t.Fatalf("must-rule dropped before the reminder (budget %d):\n%s", budget, trimmed.Markdown)
		}
	}
	if !trimmed.Truncated || !strings.Contains(trimmed.Markdown, "## My commitments\n- … 1 more omitted") ||
		strings.Count(trimmed.Markdown, "Must rule number") != 6 || strings.Contains(trimmed.Markdown, "Prefer small pull requests") {
		t.Fatalf("trimmed bundle:\n%s", trimmed.Markdown)
	}
	// With nothing else left, a few must-rules are never cut.
	tiny, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: 50})
	if strings.Count(tiny.Markdown, "Must rule number") < 5 || strings.Contains(tiny.Markdown, "Alice") {
		t.Fatalf("must floor:\n%s", tiny.Markdown)
	}
}

func TestProposeDraftsCommitmentsAreGlobal(t *testing.T) {
	w := newWorld(t, service.WithClock(func() time.Time { return p7Now }))
	ctx := context.Background()
	src := sourceNode(t, w.svc, "file:///session.jsonl")
	drafts := []extract.Draft{
		{Kind: domain.KindCommitment, Title: "Send the report", Confidence: 0.9, Evidence: "I'll send Alice the report by Friday",
			Attrs: json.RawMessage(`{"counterparty":"Alice","direction":"i_owe","origin":"session"}`)},
		// A bad date falls back to who and which way instead of losing the draft.
		{Kind: domain.KindCommitment, Title: "Share keys", Confidence: 0.9, Evidence: "Bob shares the keys on 31.10",
			Attrs: json.RawMessage(`{"counterparty":"Bob","direction":"owed_to_me","due":"31.10","origin":"session"}`)},
	}
	res, err := w.svc.ProposeDrafts(ctx, src, "be", drafts, "ingest:session")
	if err != nil || res.Created != 2 {
		t.Fatalf("propose = %+v, %v", res, err)
	}
	views, _, err := w.svc.ReviewQueue(ctx, 10)
	if err != nil || len(views) != 2 {
		t.Fatalf("queue = %d, %v", len(views), err)
	}
	for _, v := range views {
		if v.Node.Kind != domain.KindCommitment || v.Node.ProjectID != nil || v.Node.Status != domain.StatusDraft {
			t.Fatalf("draft %+v", v.Node)
		}
		a, _ := domain.DecodeCommitment(v.Node.Attrs)
		if a.Origin != "session" || a.Due != "" {
			t.Fatalf("attrs %+v", a)
		}
	}
	// Drafts are not commitments yet.
	if res, _ := w.svc.Commitments(ctx, service.CommitmentsInput{Status: "all"}); res.Total != 0 {
		t.Fatalf("drafts listed: %s", titles(res.Items))
	}
}
