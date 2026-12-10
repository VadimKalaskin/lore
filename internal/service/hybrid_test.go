package service_test

import (
	"context"
	"strings"
	"testing"

	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/embed/embedtest"
	"github.com/VadimKalaskin/lore/internal/service"
)

// bridgeBody is long enough that two titles over it stay ≥ 0.92 cosine
// under the bag-of-words fake embedder.
var bridgeBody = strings.Repeat("The mobile assistant calls assistant-gateway over WebSocket. "+
	"Action names and JSON payload shapes are a public contract shared with the Flutter app. ", 3)

func TestVectorDedup(t *testing.T) {
	fake := embedtest.New()
	w := newWorld(t, service.WithEmbedder(fake))
	ctx := context.Background()
	id := remember(t, w.svc, service.WriteInput{
		Kind: "decision", Title: "WS actions are the assistant contract", Body: bridgeBody, Project: "be",
	})
	n, _ := w.svc.Store().GetNode(ctx, id)
	if n.EmbeddingStatus != "done" {
		t.Fatalf("dedup vector not stored: %s", n.EmbeddingStatus)
	}

	// A differently worded title over the same body: trigram misses it,
	// cosine ≥ 0.92 catches it.
	paraphrase := service.WriteInput{
		Kind: "decision", Title: "Bridge websocket API is frozen", Body: bridgeBody, Project: "be",
	}
	res, err := w.svc.Remember(ctx, paraphrase, service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if res.ID != nil || len(res.DuplicateCandidates) != 1 || res.DuplicateCandidates[0].ID != id {
		t.Fatalf("vector dedup missed: %+v", res)
	}
	// Propose turns it into an update proposal.
	paraphrase.Evidence = "we froze the bridge API"
	prop, err := w.svc.Propose(ctx, paraphrase, service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	draft, _ := w.svc.Store().GetNode(ctx, *prop.ID)
	if draft.UpdateOf == nil || *draft.UpdateOf != id {
		t.Fatalf("propose update_of = %v", draft.UpdateOf)
	}
	// Other kind, other project or an unrelated text: not duplicates.
	for _, in := range []service.WriteInput{
		{Kind: "note", Title: "Bridge websocket API is frozen", Body: bridgeBody, Project: "be"},
		{Kind: "decision", Title: "Bridge websocket API is frozen", Body: bridgeBody, Project: "mobile"},
		{Kind: "decision", Title: "Use staging as the default branch", Body: "Release from master.", Project: "be"},
	} {
		remember(t, w.svc, in)
	}
	// force skips dedup.
	if res, err := w.svc.Remember(ctx, service.WriteInput{
		Kind: "decision", Title: "Bridge websocket API is frozen", Body: bridgeBody, Project: "be", Force: true,
	}, service.ActorUser); err != nil || res.ID == nil {
		t.Fatalf("force: %+v %v", res, err)
	}
}

// TestScenarioA6: with Ollama down writes work and search is degraded; once
// it is back the worker catches up and search uses vectors again.
func TestScenarioA6(t *testing.T) {
	fake := embedtest.New()
	fake.SetDown(true)
	w := newWorld(t, service.WithEmbedder(fake))
	ctx := context.Background()

	id := remember(t, w.svc, service.WriteInput{
		Kind: "decision", Title: "WS-экшены assistant-gateway — контракт мобильного ассистента",
		Body: bridgeBody, Project: "be",
	})
	n, _ := w.svc.Store().GetNode(ctx, id)
	if n.EmbeddingStatus != "pending" {
		t.Fatalf("status = %s", n.EmbeddingStatus)
	}
	res, err := w.svc.Search(ctx, service.SearchInput{Query: "WebSocket contract", Project: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Degraded || len(res.Hits) != 1 || res.Hits[0].ID != id {
		t.Fatalf("down: %+v", res)
	}

	fake.SetDown(false)
	if _, err := embed.NewWorker(w.svc.Store(), fake, nil).Drain(ctx, nil); err != nil {
		t.Fatal(err)
	}
	counts, _ := w.svc.Store().EmbeddingCounts(ctx)
	if counts["pending"] != 0 {
		t.Fatalf("counts after catch-up = %v", counts)
	}
	// A query with no full-text match is found by vectors alone.
	res, err = w.svc.Search(ctx, service.SearchInput{Query: "flutter payload shapes", Project: "mobile", Kinds: []string{"decision"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Degraded || len(res.Hits) == 0 || res.Hits[0].ID != id {
		t.Fatalf("up: %+v", res)
	}
}

func TestSearchWithoutEmbedderIsDegraded(t *testing.T) {
	w := newWorld(t)
	remember(t, w.svc, service.WriteInput{Kind: "note", Title: "Pint checks style", Project: "be"})
	res, err := w.svc.Search(context.Background(), service.SearchInput{Query: "pint"})
	if err != nil || !res.Degraded || len(res.Hits) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}
