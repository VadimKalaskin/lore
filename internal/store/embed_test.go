package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// unit returns a 1024-dim vector with 1 at index i (cosine 0 between
// different indices, 1 with itself).
func unit(i int) []float32 {
	v := make([]float32, 1024)
	v[i] = 1
	return v
}

func TestFormatVector(t *testing.T) {
	if got := store.FormatVector([]float32{1, -0.5, 0.25}); got != "[1,-0.5,0.25]" {
		t.Fatalf("got %s", got)
	}
}

func TestEmbeddingLifecycle(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	p := project(t, st, "be")
	a := mustCreate(t, st, store.NewNode{Kind: domain.KindDecision, Title: "A", ProjectID: &p.ID})
	b := mustCreate(t, st, store.NewNode{Kind: domain.KindDecision, Title: "B", ProjectID: &p.ID})

	pending, err := st.PendingEmbeddings(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 3 || pending[0].ID != p.ID || pending[2].ID != b.ID {
		t.Fatalf("pending = %+v", pending)
	}

	if ok, err := st.SetEmbedding(ctx, a.ID, a.Version, unit(0)); err != nil || !ok {
		t.Fatalf("set a: %v %v", ok, err)
	}
	// A stale version is not written: the node stays pending.
	if _, err := st.UpdateNode(ctx, b.ID, func(n domain.Node) (domain.Node, error) {
		n.Body = "changed"
		return n, nil
	}, "edit", "test"); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.SetEmbedding(ctx, b.ID, b.Version, unit(1)); err != nil || ok {
		t.Fatalf("stale set b: %v %v", ok, err)
	}
	if ok, _ := st.SetEmbedding(ctx, b.ID, b.Version+1, unit(1)); !ok {
		t.Fatal("set b v2 failed")
	}
	if err := st.MarkEmbeddingFailed(ctx, p.ID, p.Version); err != nil {
		t.Fatal(err)
	}
	counts, err := st.EmbeddingCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts["done"] != 2 || counts["failed"] != 1 || counts["pending"] != 0 {
		t.Fatalf("counts = %v", counts)
	}

	// Similar: same kind and project only, threshold applies.
	sim, err := st.SimilarByEmbedding(ctx, domain.KindDecision, &p.ID, unit(0), 0.92, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(sim) != 1 || sim[0].Node.ID != a.ID || sim[0].Similarity < 0.999 {
		t.Fatalf("similar = %+v", sim)
	}
	if sim, _ := st.SimilarByEmbedding(ctx, domain.KindDecision, nil, unit(0), 0.92, 5); len(sim) != 0 {
		t.Fatalf("global similar = %+v", sim)
	}

	// Vector search ranks by cosine.
	rows, err := st.Q().SearchVector(ctx, dbq.SearchVectorParams{
		Embedding: store.FormatVector(unit(1)), Statuses: []string{"active"}, Kinds: []string{},
		Since: time.Time{}, Lim: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != b.ID || rows[0].ProjectSlug != "be" {
		t.Fatalf("vector rows = %+v", rows)
	}

	// Changing attrs re-queues the embedding (the text includes attrs).
	if _, err := st.UpdateNode(ctx, a.ID, func(n domain.Node) (domain.Node, error) {
		n.Attrs = []byte(`{"context":"new"}`)
		return n, nil
	}, "attrs", "test"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.GetNode(ctx, a.ID); n.EmbeddingStatus != "pending" {
		t.Fatalf("after attrs change: %s", n.EmbeddingStatus)
	}

	if n, err := st.ResetEmbeddings(ctx, []string{"failed", "done"}); err != nil || n != 2 {
		t.Fatalf("reset = %d %v", n, err)
	}
}

func TestSummaryDerivedAndFollowsBody(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	auto := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "N", Body: "First sentence. Second."})
	if auto.Summary != "First sentence." {
		t.Fatalf("derived = %q", auto.Summary)
	}
	authored := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "M", Summary: "Own words", Body: "Body one."})
	conv := mustCreate(t, st, store.NewNode{Kind: domain.KindConvention, Title: "Use pint", Summary: "ignored",
		Attrs: []byte(`{"category":"code_style","rule":"Use pint","enforcement":"must"}`)})
	if authored.Summary != "Own words" || conv.Summary != "Use pint" {
		t.Fatalf("authored %q conv %q", authored.Summary, conv.Summary)
	}
	edit := func(n domain.Node) domain.Node {
		got, err := st.UpdateNode(ctx, n.ID, func(c domain.Node) (domain.Node, error) {
			c.Body = "Changed body. More."
			return c, nil
		}, "edit", "test")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := edit(auto); got.Summary != "Changed body." {
		t.Fatalf("auto after edit = %q", got.Summary)
	}
	if got := edit(authored); got.Summary != "Own words" {
		t.Fatalf("authored after edit = %q", got.Summary)
	}
	// Backfill fills rows that predate the column and is idempotent.
	if _, err := st.Pool().Exec(ctx, "UPDATE nodes SET summary = '' WHERE id = $1", auto.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.BackfillSummaries(ctx); err != nil || n != 1 {
		t.Fatalf("backfill = %d %v", n, err)
	}
	if n, _ := st.BackfillSummaries(ctx); n != 0 {
		t.Fatalf("second backfill = %d", n)
	}
	got, _ := st.GetNode(ctx, auto.ID)
	if got.Summary != "Changed body." || got.Version != auto.Version+1 {
		t.Fatalf("after backfill %q v%d", got.Summary, got.Version)
	}
}

func TestPendingEmbeddingsPreferActiveNodes(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	create := func(title string, status domain.Status) domain.Node {
		return mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: title, Status: status})
	}
	old := create("Previous version", domain.StatusSuperseded)
	first := create("First active note", domain.StatusActive)
	archived := create("Archived note", domain.StatusArchived)
	second := create("Second active note", domain.StatusActive)

	check := func(want ...domain.Node) {
		t.Helper()
		got, err := st.PendingEmbeddings(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("got %d pending nodes, want %d", len(got), len(want))
		}
		for i, n := range want {
			if got[i].ID != n.ID {
				t.Fatalf("item %d: got %q, want %q", i, got[i].Title, n.Title)
			}
		}
	}
	check(first, second)
	for _, n := range []domain.Node{first, second} {
		if ok, err := st.SetEmbedding(ctx, n.ID, n.Version, unit(0)); err != nil || !ok {
			t.Fatalf("set embedding: %v, %v", ok, err)
		}
	}
	check(old, archived)
}
