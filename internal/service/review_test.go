package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/service"
)

func propose(t *testing.T, svc *service.Service, in service.WriteInput) uuid.UUID {
	t.Helper()
	res, err := svc.Propose(context.Background(), in, service.Actor("ingest:test"))
	if err != nil || res.ID == nil {
		t.Fatalf("propose %q: %+v, %v", in.Title, res, err)
	}
	return *res.ID
}

func sourceNode(t *testing.T, svc *service.Service, uri string) domain.Node {
	t.Helper()
	n, _, err := svc.RecordSource(context.Background(), service.SourceInput{URI: uri, Hash: "h1", SourceType: "session",
		Title: "session", Actor: "ingest:test"})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReviewApproveEditRejectMerge(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.svc
	src := sourceNode(t, svc, "file:///s.jsonl")
	link := []service.LinkInput{{Type: "derived_from", ToID: src.ID.String()}}

	plain := propose(t, svc, service.WriteInput{Kind: "note", Title: "Redis is only a cache", Body: "b", Project: "be",
		Evidence: "Redis у нас только кэш", Links: link})
	edited := propose(t, svc, service.WriteInput{Kind: "convention", Title: "tests in go", Project: "be",
		Attrs: json.RawMessage(`{"category":"testing"}`), Evidence: "tests are required", Links: link})
	rejected := propose(t, svc, service.WriteInput{Kind: "note", Title: "noise", Evidence: "some noise here"})

	views, total, err := svc.ReviewQueue(ctx, 10)
	if err != nil || total != 3 || len(views) != 3 {
		t.Fatalf("queue = %d/%d, %v", len(views), total, err)
	}
	if views[0].Node.ID != plain || len(views[0].Sources) != 1 || views[0].Sources[0].URI != "file:///s.jsonl" || views[0].Project != "be" {
		t.Fatalf("first view = %+v", views[0])
	}

	n, err := svc.Approve(ctx, plain, nil, service.ActorUser)
	if err != nil || n.Status != domain.StatusActive || n.ID != plain {
		t.Fatalf("approve = %+v, %v", n, err)
	}
	if _, err := svc.Approve(ctx, plain, nil, service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("approving an active node must fail: %v", err)
	}

	title := "Write tests for every Go package"
	n, err = svc.Approve(ctx, edited, &service.Patch{Title: &title, Attrs: json.RawMessage(`{"enforcement":"must"}`)}, service.ActorUser)
	ca, _ := domain.DecodeConvention(n.Attrs)
	if err != nil || n.Title != title || ca.Enforcement != "must" || ca.Rule != title || n.Status != domain.StatusActive {
		t.Fatalf("edit+approve = %+v (%+v), %v", n, ca, err)
	}
	hist, _ := svc.Store().History(ctx, edited)
	if hist[len(hist)-1].Reason != "review: edit+approve" || hist[len(hist)-1].ChangedBy != "user" {
		t.Fatalf("history = %+v", hist[len(hist)-1])
	}
	bad := "draft"
	if _, err := svc.Approve(ctx, rejected, &service.Patch{Status: &bad}, service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatal("status edit during review must fail")
	}

	if err := svc.Reject(ctx, rejected, "noise", service.ActorUser); err != nil {
		t.Fatal(err)
	}
	if r, _ := svc.Store().GetNode(ctx, rejected); r.Status != domain.StatusRejected {
		t.Fatalf("rejected status = %s", r.Status)
	}

	// Merge a new draft into the approved note.
	merge := propose(t, svc, service.WriteInput{Kind: "note", Title: "Redis TTL", Body: "TTL ключей — 1 час.", Project: "be",
		Evidence: "TTL ключей час", Tags: []string{"redis"}, Links: link, Force: true})
	n, err = svc.MergeInto(ctx, merge, plain, service.ActorUser)
	if err != nil || !strings.HasSuffix(n.Body, "TTL ключей — 1 час.") || !slices.Contains(n.Tags, "redis") {
		t.Fatalf("merge = %+v, %v", n, err)
	}
	if m, _ := svc.Store().GetNode(ctx, merge); m.Status != domain.StatusRejected {
		t.Fatalf("merged draft status = %s", m.Status)
	}
	if _, err := svc.MergeInto(ctx, rejected, plain, service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatal("merging a non-draft must fail")
	}
	if _, total, _ := svc.ReviewQueue(ctx, 10); total != 0 {
		t.Fatalf("queue after review = %d", total)
	}
}

// A draft that duplicates an active node is an update proposal; approving
// it updates the target in place and closes the draft.
func TestReviewApproveUpdateProposal(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.svc
	target := remember(t, svc, service.WriteInput{Kind: "decision", Title: "Use pgx for PostgreSQL access", Body: "old", Project: "be"})
	src := sourceNode(t, svc, "file:///s2.jsonl")

	d := propose(t, svc, service.WriteInput{Kind: "decision", Title: "Use pgx for PostgreSQL access", Body: "new reasoning", Project: "be",
		Evidence: "решили оставить pgx", Links: []service.LinkInput{{Type: "derived_from", ToID: src.ID.String()}}})
	view, err := svc.Draft(ctx, d)
	if err != nil || view.UpdateOf == nil || view.UpdateOf.ID != target {
		t.Fatalf("draft view = %+v, %v", view, err)
	}
	n, err := svc.Approve(ctx, d, nil, service.ActorUser)
	if err != nil || n.ID != target || n.Body != "new reasoning" || n.Version != 2 {
		t.Fatalf("approve update = %+v, %v", n, err)
	}
	if dn, _ := svc.Store().GetNode(ctx, d); dn.Status != domain.StatusRejected {
		t.Fatalf("applied draft status = %s", dn.Status)
	}
	srcs, _ := svc.Store().DerivedFrom(ctx, target)
	if len(srcs) != 1 || srcs[0].ID != src.ID {
		t.Fatalf("target sources = %+v", srcs)
	}
}

func TestProposeDraftsSkipsKnownQuotes(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := w.svc
	src := sourceNode(t, svc, "file:///s3.jsonl")
	drafts := []extract.Draft{
		{Kind: domain.KindConvention, Title: "Prefix commits with ACME", Confidence: 0.9, Evidence: "Коммиты  с префиксом ACME",
			Attrs: json.RawMessage(`{"category":"commit_style","decided_at":"bad"}`)},
		{Kind: domain.KindDecision, Title: "Bad date", Confidence: 0.8, Evidence: "decided long ago",
			Attrs: json.RawMessage(`{"decided_at":"yesterday"}`)},
	}
	res, err := svc.ProposeDrafts(ctx, src, "be", drafts, "ingest:test")
	if err != nil || res.Created != 2 || res.Invalid != 0 {
		t.Fatalf("first = %+v, %v", res, err)
	}
	// Same quotes (whitespace and case differ) are recognised.
	drafts[0].Evidence = "коммиты с префиксом acme"
	res, err = svc.ProposeDrafts(ctx, src, "be", drafts, "ingest:test")
	if err != nil || res.Created != 0 || res.Repeated != 2 {
		t.Fatalf("second = %+v, %v", res, err)
	}
	// The same quote may be proposed for another project, unless rejected.
	res, err = svc.ProposeDrafts(ctx, src, "mobile", drafts[:1], "ingest:test")
	if err != nil || res.Created != 1 {
		t.Fatalf("other project = %+v, %v", res, err)
	}
	views, _, _ := svc.ReviewQueue(ctx, 10)
	for _, v := range views {
		if v.Node.Title == "Bad date" {
			if err := svc.Reject(ctx, v.Node.ID, "", service.ActorUser); err != nil {
				t.Fatal(err)
			}
		}
	}
	res, _ = svc.ProposeDrafts(ctx, src, "mobile", drafts[1:], "ingest:test")
	if res.Created != 0 || res.Repeated != 1 {
		t.Fatalf("rejected quote in another project = %+v", res)
	}
	if service.EvidenceHash("A  b") != service.EvidenceHash("a b") {
		t.Fatal("evidence hash must normalise")
	}
	// Unknown project slug is an input error, reported as invalid drafts.
	res, err = svc.ProposeDrafts(ctx, src, "nope", []extract.Draft{{Kind: domain.KindNote, Title: "x", Evidence: "fresh quote"}}, "ingest:test")
	if err != nil || res.Invalid != 1 {
		t.Fatalf("unknown project = %+v, %v", res, err)
	}
}

func TestRecordSourceIdempotent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	in := service.SourceInput{URI: "file:///t.jsonl", Hash: "h1", SourceType: "session", Title: "s", Project: "be", Actor: "ingest:test"}
	a, same, err := w.svc.RecordSource(ctx, in)
	if err != nil || same || a.ProjectID == nil {
		t.Fatalf("create = %+v, %v, %v", a, same, err)
	}
	b, same, _ := w.svc.RecordSource(ctx, in)
	if !same || b.ID != a.ID || b.Version != 1 {
		t.Fatalf("same hash = %+v, %v", b, same)
	}
	in.Hash = "h2"
	c, same, _ := w.svc.RecordSource(ctx, in)
	if same || c.ID != a.ID || c.Version != 2 {
		t.Fatalf("new hash = %+v, %v", c, same)
	}
}
