package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/embed/embedtest"
	"github.com/VadimKalaskin/lore/internal/service"
)

func TestSummaryOnWrites(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use pgvector", Project: "be",
		Body: "## Why\n\nPostgres already runs locally. One database covers graph, FTS and vectors."})
	n, _ := w.svc.Store().GetNode(ctx, id)
	if n.Summary != "Postgres already runs locally." {
		t.Fatalf("derived summary = %q", n.Summary)
	}
	_, err := w.svc.Remember(ctx, service.WriteInput{Kind: "note", Title: "x", Project: "be",
		Summary: strings.Repeat("a", 121)}, service.ActorUser)
	if !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("long summary err = %v", err)
	}
	s := "Local, free, one DB"
	upd, err := w.svc.Update(ctx, id, service.Patch{Summary: &s}, "shorter", service.ActorUser)
	if err != nil || upd.Summary != s {
		t.Fatalf("patch summary = %q %v", upd.Summary, err)
	}
	empty := ""
	upd, _ = w.svc.Update(ctx, id, service.Patch{Summary: &empty}, "back to derived", service.ActorUser)
	if upd.Summary != "Postgres already runs locally." {
		t.Fatalf("reset summary = %q", upd.Summary)
	}
	if _, err := w.svc.Context(ctx, service.ContextInput{Project: "be", Detail: "l2"}); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("detail l2 err = %v", err)
	}
}

// seedDecisions adds n decisions with substantial key fields to project be.
func seedDecisions(t *testing.T, svc *service.Service, n int) {
	t.Helper()
	for i := range n {
		attrs, _ := json.Marshal(map[string]any{
			"decision": fmt.Sprintf("Decision %d: route every mobile request through the gateway, keep payloads versioned "+
				"and reject unknown fields so that old clients fail loudly instead of silently.", i),
			"consequences": "Clients must send the version header. Servers keep two versions alive for one release.",
		})
		remember(t, svc, service.WriteInput{Kind: "decision", Title: fmt.Sprintf("Gateway rule %02d", i), Project: "be",
			Body: fmt.Sprintf("Gateway rule %d keeps clients and servers in step.", i), Attrs: attrs, Force: true})
	}
}

func TestContextDetailLevels(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Prefix commits with ACME-xxx", Project: "be",
		Attrs: json.RawMessage(`{"category":"commit_style","enforcement":"must"}`)})
	seedDecisions(t, w.svc, 5)

	l1, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", Detail: "l1"})
	l0, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", Detail: "l0"})
	auto, _ := w.svc.Context(ctx, service.ContextInput{Project: "be"})
	if c := strings.Count(l1.Markdown, "Consequences:"); c != 5 {
		t.Fatalf("l1 has %d decisions with key fields:\n%s", c, l1.Markdown)
	}
	if strings.Contains(l0.Markdown, "Consequences:") || l0.Tokens >= auto.Tokens || auto.Tokens >= l1.Tokens {
		t.Fatalf("token order l0 %d < auto %d < l1 %d violated", l0.Tokens, auto.Tokens, l1.Tokens)
	}
	if c := strings.Count(auto.Markdown, "Consequences:"); c != 3 {
		t.Fatalf("auto has %d L1 decisions, want top 3:\n%s", c, auto.Markdown)
	}
	for _, line := range strings.Split(l0.Markdown, "\n") {
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		text := line[:strings.Index(line, " _(")]
		if n := len([]rune(strings.TrimPrefix(text, "- [commit_style] "))); n > 2+120 {
			t.Fatalf("L0 line too long (%d): %s", n, line)
		}
		if !strings.Contains(line, "id: ") {
			t.Fatalf("L0 line without id: %s", line)
		}
	}
}

// TestContextAutoFitsTwiceL1 is the ADR-0003 DoD on a budget-bound project:
// at 4000 tokens auto shows at least twice as many items as l1, demoting
// before dropping.
func TestContextAutoFitsTwiceL1(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	seedDecisions(t, w.svc, 30)
	for i := range 30 {
		attrs, _ := json.Marshal(map[string]any{
			"goal":  fmt.Sprintf("Plan %d: migrate the reporting pipeline to the new queue without downtime for customers", i),
			"steps": []map[string]any{{"text": "dual write to both queues for a week", "done": true}, {"text": "switch readers and drop the old queue", "done": false}},
		})
		remember(t, w.svc, service.WriteInput{Kind: "plan", Title: fmt.Sprintf("Queue migration %02d", i), Project: "be",
			Attrs: attrs, Force: true})
	}
	for i := range 30 {
		attrs, _ := json.Marshal(map[string]any{"change_type": "api_contract", "breaking": i%3 == 0,
			"affected": []string{"acme-mobile", "acme-web", "partner integrations using the v1 webhooks"}})
		remember(t, w.svc, service.WriteInput{Kind: "change", Title: fmt.Sprintf("Webhook payload change %02d", i), Project: "be",
			Body: "Renamed fields in the order webhook payload.", Attrs: attrs, Force: true})
	}
	const budget = service.DefaultContextTokens
	l1, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", Detail: "l1", MaxTokens: budget})
	auto, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: budget})
	if !l1.Truncated || l1.Tokens > budget || auto.Tokens > budget {
		t.Fatalf("l1 %d (truncated %v), auto %d tokens", l1.Tokens, l1.Truncated, auto.Tokens)
	}
	t.Logf("max_tokens=%d: auto %d items (%d tokens), l1 %d items (%d tokens)", budget, auto.Items, auto.Tokens, l1.Items, l1.Tokens)
	if auto.Items < 2*l1.Items {
		t.Fatalf("auto fits %d items, l1 %d: want ≥ 2×\n%s\n-----\n%s", auto.Items, l1.Items, auto.Markdown, l1.Markdown)
	}
	// Demotion first: under pressure auto turns its L1 decisions into
	// one-liners before dropping anything.
	tight, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: 400})
	if strings.Contains(tight.Markdown, "Consequences:") && strings.Contains(tight.Markdown, "more omitted") {
		t.Fatalf("dropped items while L1 lines remain:\n%s", tight.Markdown)
	}
}

func TestContextDecisionsStayInScope(t *testing.T) {
	fake := embedtest.New()
	w := newWorld(t, service.WithEmbedder(fake))
	ctx := context.Background()
	mob, _ := w.svc.ResolveScope(ctx, "mobile")
	own := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Mobile caches tokens", Project: "mobile"})
	global := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "All services log JSON"})
	affects := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Bridge WS actions are a contract", Project: "be",
		Links: []service.LinkInput{{Type: "affects", ToID: mob.Project.ID.String()}}})
	foreign := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Backend uses Laravel queues", Project: "be"})

	// Vectors return every decision for any task; the bundle keeps scope.
	c, err := w.svc.Context(ctx, service.ContextInput{Project: "mobile", Task: "backend queues and tokens"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{own, global, affects} {
		if !strings.Contains(c.Markdown, id.String()) {
			t.Errorf("missing %s:\n%s", id, c.Markdown)
		}
	}
	if strings.Contains(c.Markdown, foreign.String()) {
		t.Fatalf("foreign decision leaked into mobile context:\n%s", c.Markdown)
	}
}
