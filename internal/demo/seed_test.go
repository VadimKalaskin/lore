package demo_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/demo"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/eval"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// ftsMinRecall is the recall@5 the golden set must reach on the demo data
// without vectors (CI has no Ollama). Measured 0.919; see eval/README.md.
const ftsMinRecall = 0.85

func newService(t *testing.T, opts ...service.Option) *service.Service {
	t.Helper()
	pool, _ := env.Fresh(t)
	return service.New(store.New(pool), opts...)
}

func expectedTotal() int {
	n := 0
	for _, p := range demo.Projects() {
		n += 1 + len(p.Components)
	}
	return n + len(demo.Items())
}

func TestSeedGuardsAndReset(t *testing.T) {
	ctx := context.Background()
	svc := newService(t)

	rep, err := demo.Seed(ctx, svc, demo.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total() != expectedTotal() || rep.Drafts != 3 || rep.Root != demo.DefaultRoot {
		t.Fatalf("report %+v, total %d, want %d", rep, rep.Total(), expectedTotal())
	}
	inv, err := demo.Inventory(ctx, svc.Store())
	if err != nil || len(inv.Demo) != expectedTotal() || inv.Other != 0 {
		t.Fatalf("inventory: %d demo, %d other, %v", len(inv.Demo), inv.Other, err)
	}
	statuses := map[string]int{}
	for _, n := range inv.Demo {
		statuses[n.Status]++
	}
	if statuses["draft"] != 3 || statuses["superseded"] != 1 {
		t.Fatalf("statuses %v", statuses)
	}
	if q, total, err := svc.ReviewQueue(ctx, 10); err != nil || total != 3 || len(q) != 3 {
		t.Fatalf("review queue: %d %d %v", len(q), total, err)
	}
	if n, err := svc.OverdueCommitments(ctx); err != nil || n != 1 {
		t.Fatalf("overdue commitments: %d %v", n, err)
	}
	// Component-scoped writes landed in their components.
	conv, err := svc.Conventions(ctx, "/demo/acme-api/services/billing/invoice.go", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !hasConvention(conv, "Store money as integer minor units, never as float") {
		t.Fatalf("billing path does not resolve the money convention: %+v", conv)
	}
	if conv, _ := svc.Conventions(ctx, "acme-web", "", ""); hasConvention(conv, "Store money as integer minor units, never as float") {
		t.Fatal("billing convention leaked into acme-web")
	}

	// A second run is refused; --force replaces the demo data.
	if _, err := demo.Seed(ctx, svc, demo.Options{}); !errors.Is(err, demo.ErrAlreadySeeded) {
		t.Fatalf("second seed: %v", err)
	}
	rep, err = demo.Seed(ctx, svc, demo.Options{Force: true})
	if err != nil || rep.Replaced != expectedTotal() || rep.Total() != expectedTotal() {
		t.Fatalf("forced reseed: %+v %v", rep, err)
	}

	// User knowledge next to the demo: one global node, one inside acme-web.
	mine := remember(t, svc, service.WriteInput{Kind: "note", Title: "My own global note", Body: "Not demo data."})
	inWeb := remember(t, svc, service.WriteInput{Kind: "note", Title: "My note about the web app", Body: "Not demo data either.", Project: "acme-web"})

	res, err := demo.Reset(ctx, svc.Store())
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != expectedTotal()-1 || len(res.Kept) != 1 || res.Kept[0] != "acme-web" {
		t.Fatalf("reset %+v", res)
	}
	inv, _ = demo.Inventory(ctx, svc.Store())
	if len(inv.Demo) != 1 || inv.Demo[0].Title != "acme-web" || inv.Other != 2 {
		t.Fatalf("after reset: %d demo, %d other", len(inv.Demo), inv.Other)
	}
	for _, id := range []string{mine, inWeb} {
		if _, err := svc.Get(ctx, mustUUID(t, id), false, false); err != nil {
			t.Fatalf("user node %s gone: %v", id, err)
		}
	}
	// Non-demo nodes block a plain seed; --force still refuses to adopt
	// the user's acme-web project.
	if _, err := demo.Seed(ctx, svc, demo.Options{}); !errors.Is(err, demo.ErrNotEmpty) {
		t.Fatalf("seed over user data: %v", err)
	}
}

func TestSeedNextToUserDataWithForce(t *testing.T) {
	ctx := context.Background()
	svc := newService(t)
	mine := remember(t, svc, service.WriteInput{Kind: "note", Title: "Personal reminder", Body: "Water the plants."})
	if _, err := demo.Seed(ctx, svc, demo.Options{}); !errors.Is(err, demo.ErrNotEmpty) {
		t.Fatalf("seed over user data: %v", err)
	}
	root := filepath.Join(t.TempDir(), "acme")
	if _, err := demo.Seed(ctx, svc, demo.Options{Force: true, Root: root}); err != nil {
		t.Fatal(err)
	}
	sc, err := svc.ResolveScope(ctx, filepath.Join(root, "acme-api", "services", "auth", "jwt.go"))
	if err != nil || sc.Slug() != "acme-api" || sc.ComponentPath() != "services/auth" {
		t.Fatalf("scope %+v %v", sc, err)
	}
	res, err := demo.Reset(ctx, svc.Store())
	if err != nil || res.Deleted != expectedTotal() || len(res.Kept) != 0 {
		t.Fatalf("reset %+v %v", res, err)
	}
	inv, _ := demo.Inventory(ctx, svc.Store())
	if len(inv.Demo) != 0 || inv.Other != 1 {
		t.Fatalf("after reset: %d demo, %d other", len(inv.Demo), inv.Other)
	}
	if _, err := svc.Get(ctx, mustUUID(t, mine), false, false); err != nil {
		t.Fatal(err)
	}
}

// TestGoldenSetFTS runs eval/queries.yaml against the demo data without
// vectors, the path CI can exercise.
func TestGoldenSetFTS(t *testing.T) {
	svc := newService(t)
	rep := runGoldenSet(t, svc)
	if rep.Degraded != len(rep.Results) {
		t.Fatalf("expected every query to be full-text only, got %d of %d", rep.Degraded, len(rep.Results))
	}
	if rep.Recall < ftsMinRecall {
		t.Fatalf("recall@%d %.3f < %.2f", rep.K, rep.Recall, ftsMinRecall)
	}
}

// TestGoldenSetHybrid measures the golden set with vectors. It needs a local
// Ollama with bge-m3: LORE_DEMO_OLLAMA=http://127.0.0.1:11434 go test -run Hybrid.
func TestGoldenSetHybrid(t *testing.T) {
	url := os.Getenv("LORE_DEMO_OLLAMA")
	if url == "" {
		t.Skip("set LORE_DEMO_OLLAMA to an Ollama URL with bge-m3 to measure hybrid search")
	}
	emb := embed.NewOllama(url, "bge-m3")
	svc := newService(t, service.WithEmbedder(emb))
	runGoldenSet(t, svc, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, err := embed.NewWorker(svc.Store(), emb, nil).Drain(ctx, nil); err != nil {
			t.Fatal(err)
		}
	})
}

func runGoldenSet(t *testing.T, svc *service.Service, afterSeed ...func()) eval.Report {
	t.Helper()
	ctx := context.Background()
	if _, err := demo.Seed(ctx, svc, demo.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, f := range afterSeed {
		f()
	}
	set, err := eval.Load(filepath.Join("..", "..", "eval", "queries.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := eval.Run(ctx, svc, set)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Results {
		if r.Recall < 1 || r.RR < 1 {
			t.Logf("recall %.2f ranks %v  %q (project %q)\n    top: %q", r.Recall, r.Ranks, r.Query.Query, r.Query.Project, r.Top)
		}
	}
	t.Logf("queries %d  recall@%d %.3f  MRR@10 %.3f  hit@1 %.3f  degraded %d",
		len(rep.Results), rep.K, rep.Recall, rep.MRR, rep.HitAt1, rep.Degraded)
	return rep
}

func remember(t *testing.T, svc *service.Service, in service.WriteInput) string {
	t.Helper()
	res, err := svc.Remember(context.Background(), in, service.ActorUser)
	if err != nil || res.ID == nil {
		t.Fatalf("remember %q: %+v %v", in.Title, res, err)
	}
	return res.ID.String()
}

func hasConvention(res service.ConventionsResult, title string) bool {
	for _, c := range res.Conventions {
		if c.Title == title {
			return true
		}
	}
	return false
}

func mustUUID(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
