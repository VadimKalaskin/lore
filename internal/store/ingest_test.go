package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

func TestCursorAndCounter(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	if c, err := st.Cursor(ctx, "git:/repo"); err != nil || c != "" {
		t.Fatalf("missing cursor = %q, %v", c, err)
	}
	for _, v := range []string{"a", "b"} {
		if err := st.SetCursor(ctx, "git:/repo", v); err != nil {
			t.Fatal(err)
		}
	}
	if c, _ := st.Cursor(ctx, "git:/repo"); c != "b" {
		t.Fatalf("cursor = %q, want b", c)
	}
	for want := 1; want <= 3; want++ {
		n, err := st.IncrementCounter(ctx, "count:day")
		if err != nil || n != want {
			t.Fatalf("increment = %d, %v; want %d", n, err, want)
		}
	}
}

func TestJobQueueLifecycle(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	if _, err := st.ClaimJob(ctx, []string{"a"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty queue claim err = %v, want ErrNotFound", err)
	}
	low, _ := st.EnqueueJob(ctx, "low", json.RawMessage(`{"k":"1"}`), time.Time{})
	high, _ := st.EnqueueJob(ctx, "high", json.RawMessage(`{"k":"2"}`), time.Time{})
	_, _ = st.EnqueueJob(ctx, "high", json.RawMessage(`{}`), time.Now().Add(time.Hour)) // not ready

	if n, _ := st.PendingJobs(ctx, "low", json.RawMessage(`{"k":"1"}`)); n != 1 {
		t.Fatalf("pending low = %d, want 1", n)
	}
	j, err := st.ClaimJob(ctx, []string{"high", "low"})
	if err != nil || j.ID != high || j.Attempts != 1 {
		t.Fatalf("first claim = %+v, %v; want high job", j, err)
	}
	if err := st.RetryJob(ctx, j.ID, errors.New("boom"), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	j, _ = st.ClaimJob(ctx, []string{"high", "low"})
	if j.ID != high || j.Attempts != 2 {
		t.Fatalf("retried claim = %+v, want high with 2 attempts", j)
	}
	if err := st.DeferJob(ctx, j.ID, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	j, _ = st.ClaimJob(ctx, []string{"high", "low"})
	if j.Attempts != 2 {
		t.Fatalf("deferred job attempts = %d, want 2 (defer does not count)", j.Attempts)
	}
	if err := st.FinishJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	j, _ = st.ClaimJob(ctx, []string{"high", "low"})
	if j.ID != low {
		t.Fatalf("claim = %d, want low job %d", j.ID, low)
	}
	if n, _ := st.RequeueStaleJobs(ctx, time.Now().Add(time.Minute)); n != 1 {
		t.Fatalf("requeued %d stale jobs, want 1", n)
	}
	j, _ = st.ClaimJob(ctx, []string{"low"})
	if err := st.FailJob(ctx, j.ID, errors.New("fatal")); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.PendingJobs(ctx, "low", json.RawMessage(`{}`)); n != 0 {
		t.Fatalf("pending low after fail = %d, want 0", n)
	}
}

func TestDraftsEvidenceAndLookups(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	src := mustCreate(t, st, store.NewNode{Kind: domain.KindSource, Title: "doc",
		Attrs: json.RawMessage(`{"uri":"file:///a.md","content_hash":"h","source_type":"file"}`)})
	d := mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "draft", Status: domain.StatusDraft,
		Evidence: "quoted words", Links: []domain.Link{{Type: domain.EdgeDerivedFrom, ToID: src.ID}}})
	mustCreate(t, st, store.NewNode{Kind: domain.KindNote, Title: "rejected", Status: domain.StatusRejected, Evidence: "old quote"})
	mustCreate(t, st, store.NewNode{Kind: domain.KindTicket, Title: "ACME-1", Attrs: json.RawMessage(`{"key":"ACME-1"}`)})
	mustCreate(t, st, store.NewNode{Kind: domain.KindCommit, Title: "c", Attrs: json.RawMessage(`{"hash":"abc"}`)})

	drafts, err := st.Drafts(ctx, 10)
	if err != nil || len(drafts) != 1 || drafts[0].ID != d.ID {
		t.Fatalf("drafts = %v, %v", drafts, err)
	}
	if n, _ := st.CountDrafts(ctx); n != 1 {
		t.Fatalf("count drafts = %d", n)
	}
	quotes, _ := st.Evidence(ctx)
	var ev []string
	for _, q := range quotes {
		ev = append(ev, q.Evidence+"/"+string(q.Status))
	}
	slices.Sort(ev)
	if !slices.Equal(ev, []string{"old quote/rejected", "quoted words/draft"}) {
		t.Fatalf("evidence = %v", ev)
	}
	srcs, _ := st.DerivedFrom(ctx, d.ID)
	if len(srcs) != 1 || srcs[0].ID != src.ID {
		t.Fatalf("derived from = %v", srcs)
	}
	if _, err := st.TicketByKey(ctx, "ACME-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitByHash(ctx, "abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitByHash(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing commit err = %v", err)
	}
}
