package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

var activityNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// commit stores a commit node of project slug as the git poller would.
func commit(t *testing.T, svc *service.Service, slug, author, subject string, at time.Time, files []string, tickets ...string) {
	t.Helper()
	ctx := context.Background()
	p, err := svc.Store().ProjectBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	var comp *uuid.UUID
	comps, _ := svc.Store().Components(ctx)
	for _, c := range comps {
		var a domain.ComponentAttrs
		_ = json.Unmarshal(c.Attrs, &a)
		if c.ProjectID != nil && *c.ProjectID == p.ID && len(files) > 0 && strings.HasPrefix(files[0], a.Path+"/") {
			id := c.ID
			comp = &id
		}
	}
	hash := fmt.Sprintf("%040x", at.UnixNano()+int64(len(subject)))
	attrs, _ := json.Marshal(domain.CommitAttrs{Hash: hash, Author: author, CommittedAt: at.Format(time.RFC3339),
		Files: files, Branch: "main", TicketKeys: tickets})
	pid := p.ID
	if _, err := svc.Store().CreateNode(ctx, store.NewNode{Kind: domain.KindCommit, Title: subject, ProjectID: &pid,
		ComponentID: comp, Attrs: attrs, CreatedBy: "ingest:git"}); err != nil {
		t.Fatal(err)
	}
}

func TestActivity(t *testing.T) {
	w := newWorld(t, service.WithClock(func() time.Time { return activityNow }))
	ctx := context.Background()
	day := func(n int) time.Time { return activityNow.AddDate(0, 0, -n) }
	commit(t, w.svc, "be", "Alice", "ACME-7 add invoice cursor", day(1), []string{"app/Http/InvoiceController.php"}, "ACME-7")
	commit(t, w.svc, "be", "alice ", "fix bridge reconnect", day(2), []string{"src/bridge/ws.go"})
	commit(t, w.svc, "be", "Bob", "bump deps", day(3), []string{"composer.lock"})
	commit(t, w.svc, "be", "Bob", "old work", day(30), []string{"app/Old.php"})
	commit(t, w.svc, "mobile", "Carol", "new screen", day(1), []string{"lib/screens/home.dart"})

	res, err := w.svc.Activity(ctx, service.ActivityInput{Project: "be"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 3 || len(res.Authors) != 2 {
		t.Fatalf("want 3 commits by 2 authors in 7 days: %+v", res)
	}
	alice := res.Authors[0]
	if alice.Author != "Alice" || alice.Commits != 2 || len(alice.Tickets) != 1 || alice.Tickets[0] != "ACME-7" ||
		alice.Recent[0].Subject != "ACME-7 add invoice cursor" {
		t.Fatalf("alice (names merged case-insensitively, newest first): %+v", alice)
	}
	areas := map[string]int{}
	for _, a := range alice.Areas {
		areas[a.Area] = a.Commits
	}
	if areas["src/bridge"] != 1 || areas["app/Http"] != 1 {
		t.Fatalf("areas: component path and top-level dir: %+v", alice.Areas)
	}

	// A cwd inside a component narrows to it; path narrows to files.
	comp, _ := w.svc.Activity(ctx, service.ActivityInput{Project: w.beDir + "/src/bridge"})
	if comp.Commits != 1 || comp.Authors[0].Recent[0].Subject != "fix bridge reconnect" {
		t.Fatalf("component scope: %+v", comp)
	}
	file, _ := w.svc.Activity(ctx, service.ActivityInput{Project: "be", Path: "composer.lock", Days: 90})
	if file.Commits != 1 || file.Authors[0].Author != "Bob" {
		t.Fatalf("path scope: %+v", file)
	}
	// Every project, filtered by author; projects are named.
	all, _ := w.svc.Activity(ctx, service.ActivityInput{Author: "car"})
	if all.Commits != 1 || len(all.Authors[0].Projects) != 1 || all.Authors[0].Projects[0] != "mobile" {
		t.Fatalf("all projects by author: %+v", all)
	}
	if _, err := w.svc.Activity(ctx, service.ActivityInput{Days: 91}); err == nil {
		t.Fatal("days above 90 must fail")
	}
	if _, err := w.svc.Activity(ctx, service.ActivityInput{Recent: -1}); err == nil {
		t.Fatal("recent below 1 must fail")
	}

	// The context bundle tells the agent who works here.
	bundle, _ := w.svc.Context(ctx, service.ContextInput{Project: "be"})
	if !strings.Contains(bundle.Markdown, "## Team activity (7 days, from commits)\n- Alice — 2 commit(s)") ||
		!strings.Contains(bundle.Markdown, "tickets: ACME-7") {
		t.Fatalf("bundle:\n%s", bundle.Markdown)
	}
	sess, _ := w.svc.SessionContext(ctx, w.mobDir)
	if !strings.Contains(sess.Markdown, "- Carol — 1 commit(s)") {
		t.Fatalf("session bundle:\n%s", sess.Markdown)
	}
}
