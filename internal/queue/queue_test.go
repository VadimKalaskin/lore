package queue_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func TestWorkerDispatchRetryDeferFail(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()

	var seen []string
	w := queue.New(st, nil)
	w.MaxAttempts = 2
	w.Handle("ok", func(_ context.Context, j store.Job) error {
		var p struct{ N string }
		_ = json.Unmarshal(j.Payload, &p)
		seen = append(seen, p.N)
		return nil
	})
	w.Handle("flaky", func(context.Context, store.Job) error { return errors.New("try again") })
	w.Handle("defer", func(context.Context, store.Job) error {
		return &queue.DeferError{Until: time.Now().Add(time.Hour), Reason: "limit"}
	})
	w.Handle("bad", func(context.Context, store.Job) error { return queue.Permanent(errors.New("broken input")) })
	w.Handle("panic", func(context.Context, store.Job) error { panic("boom") })

	for _, typ := range []string{"ok", "flaky", "defer", "bad", "panic", "unknown"} {
		if _, err := queue.Enqueue(ctx, st, typ, map[string]string{"N": typ}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := w.Drain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// unknown has no handler and is never claimed; the rest run once each.
	if n != 5 || len(seen) != 1 || seen[0] != "ok" {
		t.Fatalf("drained %d jobs, seen %v", n, seen)
	}
	// flaky and panic are retried later (run_after in the future), the
	// deferred one waits an hour, bad failed: nothing is ready now.
	if ok, _ := w.RunOnce(ctx); ok {
		t.Fatal("no job should be ready right after a drain")
	}
	for _, typ := range []string{"flaky", "defer", "panic"} {
		if n, _ := st.PendingJobs(ctx, typ, json.RawMessage(`{}`)); n != 1 {
			t.Fatalf("%s pending = %d, want 1", typ, n)
		}
	}
	if n, _ := st.PendingJobs(ctx, "bad", json.RawMessage(`{}`)); n != 0 {
		t.Fatalf("bad pending = %d, want 0 (failed)", n)
	}
}

func TestNextMidnight(t *testing.T) {
	loc := time.FixedZone("ALMT", 5*3600)
	got := queue.NextMidnight(time.Date(2026, 10, 19, 23, 59, 0, 0, loc))
	if want := time.Date(2026, 10, 20, 0, 0, 0, 0, loc); !got.Equal(want) {
		t.Fatalf("next midnight = %v, want %v", got, want)
	}
}
