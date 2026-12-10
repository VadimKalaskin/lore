package embed_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/embed/embedtest"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func seed(t *testing.T, st *store.Store, titles ...string) []domain.Node {
	t.Helper()
	var out []domain.Node
	for _, title := range titles {
		attrs, err := domain.NormalizeAttrs(domain.KindNote, title, nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := st.CreateNode(context.Background(), store.NewNode{
			Kind: domain.KindNote, Title: title, Body: "body of " + title, Attrs: attrs, CreatedBy: "test",
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func status(t *testing.T, st *store.Store, n domain.Node) string {
	t.Helper()
	got, err := st.GetNode(context.Background(), n.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.EmbeddingStatus
}

func TestDrainBackfillsAndSurvivesOutage(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()
	titles := make([]string, 20) // more than one batch
	for i := range titles {
		titles[i] = "note " + string(rune('a'+i))
	}
	nodes := seed(t, st, titles...)

	fake := embedtest.New()
	fake.SetDown(true)
	w := embed.NewWorker(st, fake, nil)
	if _, err := w.Drain(ctx, nil); !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("down: err = %v", err)
	}
	if s := status(t, st, nodes[0]); s != "pending" {
		t.Fatalf("down: status = %s", s)
	}

	fake.SetDown(false)
	stats, err := w.Drain(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Done != 20 {
		t.Fatalf("stats = %+v", stats)
	}
	counts, _ := st.EmbeddingCounts(ctx)
	if counts["done"] != 20 || counts["pending"] != 0 {
		t.Fatalf("counts = %v", counts)
	}
}

func TestRejectedNodeEventuallyFails(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()
	nodes := seed(t, st, "good one", "poison pill", "good two")
	fake := embedtest.New()
	fake.Reject("poison")
	w := embed.NewWorker(st, fake, nil)

	// The good nodes are embedded one by one; the bad one is retried and
	// then parked as failed, never blocking the queue.
	for range 3 {
		if _, err := w.Drain(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if s := status(t, st, nodes[1]); s != "failed" {
		t.Fatalf("poison status = %s", s)
	}
	if status(t, st, nodes[0]) != "done" || status(t, st, nodes[2]) != "done" {
		t.Fatal("good nodes not embedded")
	}
}

func TestTooLongTextIsShrunkNotFailed(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()
	long := strings.Repeat("длинный документ ", 400) // 6800 runes, under MaxTextRunes
	attrs, err := domain.NormalizeAttrs(domain.KindNote, "long doc", nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNode(ctx, store.NewNode{
		Kind: domain.KindNote, Title: "long doc", Body: long, Attrs: attrs, CreatedBy: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := embedtest.New()
	fake.SetMaxRunes(2000) // the model takes less than MaxTextRunes, as bge-m3 in Ollama does
	w := embed.NewWorker(st, fake, nil)

	if _, err := w.Drain(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if s := status(t, st, n); s != "done" {
		t.Fatalf("status = %s, want done", s)
	}
}

func TestRunCatchesUpAfterOutage(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	nodes := seed(t, st, "first")
	fake := embedtest.New()
	fake.SetDown(true)
	w := embed.NewWorker(st, fake, nil)
	w.SetIntervals(10*time.Millisecond, 20*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	time.Sleep(50 * time.Millisecond)
	if s := status(t, st, nodes[0]); s != "pending" {
		t.Fatalf("while down: %s", s)
	}
	fake.SetDown(false)
	more := seed(t, st, "second")
	w.Kick()
	deadline := time.Now().Add(5 * time.Second)
	for status(t, st, nodes[0]) != "done" || status(t, st, more[0]) != "done" {
		if time.Now().After(deadline) {
			t.Fatal("worker did not catch up")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
