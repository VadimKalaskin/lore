package service_test

import (
	"strings"
	"testing"

	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/google/uuid"
)

func TestCheckpointLifecycle(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	s := w.svc
	r, err := s.ResolveReference(ctx, w.beDir+"/src/bridge/routes")
	if err != nil || r.Project != "be" {
		t.Fatal(r, err)
	}
	in := service.WorkInput{Project: r.Project, Agent: "a", Goal: "Fix invalidation", Progress: "Reproduced stale cache", Files: []string{"src/Cache.go"}, State: "open", Task: 42}
	a, err := s.Checkpoint(ctx, in)
	if err != nil || a.Version != 1 || len(a.Conflicts) != 0 {
		t.Fatal(a, err)
	}
	in.Agent = "b"
	b, err := s.Checkpoint(ctx, in)
	if err != nil || len(b.Conflicts) != 1 || !strings.Contains(b.Conflicts[0], a.ID) {
		t.Fatal(b, err)
	}
	for _, tc := range []struct {
		slug  string
		count int
	}{{"be", 2}, {"mobile", 0}} {
		hits, e := s.SearchForAgent(ctx, service.SearchInput{Project: tc.slug, Query: "task:42"})
		if e != nil || len(hits.Hits) != tc.count {
			t.Fatal(tc, hits, e)
		}
	}
	c, err := s.SessionContext(ctx, w.beDir)
	if err != nil || !strings.Contains(c.Markdown, a.ID) {
		t.Fatal(c, err)
	}
	for _, scope := range []struct {
		project     string
		task, count int
	}{{"mobile", 42, 0}, {"be", 42, 2}, {"be", 41, 0}} {
		list, err := s.Resume(ctx, scope.project, scope.task, false)
		if err != nil || len(list.Items) != scope.count {
			t.Fatal(scope, list, err)
		}
	}
	in.ID, in.Version, in.State = b.ID, b.Version, "done"
	in.Project = "mobile"
	if _, err = s.Checkpoint(ctx, in); err == nil {
		t.Fatal("cross-project update accepted")
	}
	in.Project = "be"
	if done, err := s.Checkpoint(ctx, in); err != nil || done.Version != 2 {
		t.Fatal(done, err)
	}
	if _, err = s.Checkpoint(ctx, in); err == nil {
		t.Fatal("stale update accepted")
	}
	list, err := s.Resume(ctx, "be", 0, false)
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != a.ID {
		t.Fatal(list, err)
	}
	for _, path := range []string{"../outside", "/tmp/file", ".env.local"} {
		in.ID, in.Version, in.Files = "", 0, []string{path}
		if _, err = s.Checkpoint(ctx, in); err == nil {
			t.Fatal("accepted", path)
		}
	}
}

func TestLessonReview(t *testing.T) {
	s := newWorld(t).svc
	ctx := t.Context()
	in := service.LessonInput{Project: "mobile", Query: "Invalidation", Proposal: "See https://example.org"}
	if _, err := s.Lessons(ctx, in); err == nil {
		t.Fatal("accepted identifying content")
	}
	in.Proposal = "Invalidate the cache after a successful transaction"
	draft, err := s.Lessons(ctx, in)
	if err != nil || draft.Draft == "" {
		t.Fatal(draft, err)
	}
	in.Project, in.Proposal = "be", ""
	before, err := s.Lessons(ctx, in)
	if err != nil || len(before.Matches) != 0 {
		t.Fatal(before, err)
	}
	id := uuid.MustParse(draft.Draft)
	if _, err = s.Approve(ctx, id, nil, service.ActorUser); err != nil {
		t.Fatal(err)
	}
	after, err := s.Lessons(ctx, in)
	if err != nil || len(after.Matches) != 1 || after.Matches[0].ID != draft.Draft {
		t.Fatal(after, err)
	}
}

func TestTaskCommitLinks(t *testing.T) {
	ctx := t.Context()
	s := newWorld(t).svc
	for i, project := range []string{"mobile", "be"} {
		sc, err := s.ResolveScope(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		commit, err := s.Store().CreateNode(ctx, store.NewNode{Kind: "commit", Title: "Invalidate cache", Status: "active", ProjectID: sc.ProjectID(), Attrs: []byte(`{"hash":"abcdef0` + strings.Repeat([]string{"a", "b"}[i], 33) + `"}`), CreatedBy: "ingest:git", Reason: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		in := service.WorkInput{Project: project, Agent: "a", Goal: "Cache", Progress: "Testing", State: "open", Task: 42}
		a, err := s.Checkpoint(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		in.ID, in.Version, in.Commits, in.State = a.ID, a.Version, []string{"abcdef0"}, "done"
		if _, err = s.Checkpoint(ctx, in); err != nil {
			t.Fatal(err)
		}
		hits, err := s.SearchForAgent(ctx, service.SearchInput{Project: project, Query: "task:42"})
		if err != nil || len(hits.Hits) != 2 || hits.Hits[0].ID.String() != a.ID || hits.Hits[1].ID != commit.ID {
			t.Fatal(hits, err)
		}
	}
}
