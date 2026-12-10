package git

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t *testing.T, dir, rel, msg string) string {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(msg+time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", rel)
	run(t, dir, "commit", "-q", "-m", msg)
	return run(t, dir, "rev-parse", "HEAD")
}

func TestTicketMatcher(t *testing.T) {
	m, err := NewTicketMatcher([]string{`\b[A-Z][A-Z0-9]+-\d+\b`})
	if err != nil {
		t.Fatal(err)
	}
	got := m.Keys("ACME-306: fix UTF-8 and SHA-256 handling, DNS-01 challenge, ACME-00 placeholder, see ACME-306 and ABC-12")
	if !slices.Equal(got, []string{"ACME-306", "ABC-12"}) {
		t.Fatalf("keys = %v", got)
	}
	m, _ = NewTicketMatcher([]string{`\b[A-Z][A-Z0-9]+-\d+\b`, `(?i)\bacme-\d+\b`})
	if got := m.Keys("acme-236 fix: limits, ACME-236 again, utf-8"); !slices.Equal(got, []string{"ACME-236"}) {
		t.Fatalf("case-insensitive keys = %v", got)
	}
	if _, err := NewTicketMatcher([]string{"("}); err == nil {
		t.Fatal("bad pattern must fail")
	}
}

func TestParseLogAndEmptyRepo(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	ctx := context.Background()
	tips, err := Tips(ctx, dir)
	if err != nil || len(tips) != 0 {
		t.Fatalf("empty repo tips = %v, %v", tips, err)
	}
	commits, err := Log(ctx, dir, nil, time.Time{})
	if err != nil || len(commits) != 0 {
		t.Fatalf("empty repo log = %v, %v", commits, err)
	}
	if IsRepo(ctx, t.TempDir()) {
		t.Fatal("plain dir is not a repo")
	}
}

// TestSyncScenarioA4 covers scenario A4: a commit
// "ACME-999 test" becomes a commit node linked to ticket ACME-999 and to the
// project; a change inside a component belongs to the component; merges are
// flagged; re-running is a no-op; nothing in the repository is modified.
func TestSyncScenarioA4(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()

	dir := t.TempDir()
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	run(t, dir, "init", "-q", "-b", "staging")
	hook := filepath.Join(dir, ".git", "hooks", "commit-msg")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hookBefore, _ := os.ReadFile(hook)

	pattrs, _ := json.Marshal(domain.ProjectAttrs{Slug: "be", Paths: []string{dir}})
	proj, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindProject, Title: "be", Attrs: pattrs, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	pid := proj.ID
	cattrs, _ := json.Marshal(domain.ComponentAttrs{Path: "src/bridge"})
	comp, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindComponent, Title: "bridge", ProjectID: &pid, Attrs: cattrs, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}

	tickets, _ := NewTicketMatcher([]string{`\b[A-Z][A-Z0-9]+-\d+\b`})
	opts := Options{Tickets: tickets}

	h1 := commitFile(t, dir, "README.md", "ACME-999 test")
	h2 := commitFile(t, dir, "src/bridge/main.go", "ACME-1000 bridge change\n\nDB_PASSWORD=hunter2secret")
	run(t, dir, "checkout", "-q", "-b", "feature")
	h3 := commitFile(t, dir, "src/other.go", "feature work ACME-999")
	run(t, dir, "checkout", "-q", "staging")
	commitFile(t, dir, "x.txt", "unrelated")
	run(t, dir, "merge", "-q", "--no-ff", "-m", "Merge branch feature", "feature")
	merge := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "stash", "list") // stash refs are ignored; just ensure command works

	res, err := Sync(ctx, st, proj, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.First || res.New != 5 || res.Merges != 1 || res.Tickets != 2 {
		t.Fatalf("first sync = %+v", res)
	}

	c1, err := st.CommitByHash(ctx, h1)
	if err != nil {
		t.Fatal(err)
	}
	if c1.Title != "ACME-999 test" || c1.ProjectID == nil || *c1.ProjectID != proj.ID || c1.ComponentID != nil || c1.Status != domain.StatusActive {
		t.Fatalf("commit 1 = %+v", c1)
	}
	ticket, err := st.TicketByKey(ctx, "ACME-999")
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := st.Edges(ctx, c1)
	var implements, belongs bool
	for _, e := range edges {
		implements = implements || (e.Type == domain.EdgeImplements && e.ToID == ticket.ID)
		belongs = belongs || (e.Type == domain.EdgeBelongsTo && e.ToID == proj.ID)
	}
	if !implements || !belongs {
		t.Fatalf("commit 1 edges = %+v", edges)
	}

	c2, _ := st.CommitByHash(ctx, h2)
	if c2.ComponentID == nil || *c2.ComponentID != comp.ID {
		t.Fatalf("component commit belongs to %v, want %v", c2.ComponentID, comp.ID)
	}
	if strings.Contains(c2.Body, "hunter2secret") {
		t.Fatal("commit message was not redacted")
	}
	var a2 domain.CommitAttrs
	_ = json.Unmarshal(c2.Attrs, &a2)
	if a2.Branch == "" || !slices.Equal(a2.Files, []string{"src/bridge/main.go"}) || !slices.Equal(a2.TicketKeys, []string{"ACME-1000"}) {
		t.Fatalf("commit 2 attrs = %+v", a2)
	}

	c3, _ := st.CommitByHash(ctx, h3)
	edges3, _ := st.Edges(ctx, c3)
	if !slices.ContainsFunc(edges3, func(e domain.Edge) bool { return e.Type == domain.EdgeImplements && e.ToID == ticket.ID }) {
		t.Fatal("second mention must reuse ticket ACME-999")
	}
	m, _ := st.CommitByHash(ctx, merge)
	var am domain.CommitAttrs
	_ = json.Unmarshal(m.Attrs, &am)
	if !am.Merge {
		t.Fatalf("merge commit attrs = %+v", am)
	}

	// Second run: nothing new.
	res, err = Sync(ctx, st, proj, dir, opts)
	if err != nil || res.New != 0 || res.First {
		t.Fatalf("second sync = %+v, %v", res, err)
	}

	// Rewrite history on a branch (old tip disappears), then add a commit.
	run(t, dir, "checkout", "-q", "feature")
	run(t, dir, "commit", "-q", "--amend", "-m", "feature work amended")
	run(t, dir, "reflog", "expire", "--expire=now", "--all")
	run(t, dir, "gc", "-q", "--prune=now")
	run(t, dir, "checkout", "-q", "staging")
	h5 := commitFile(t, dir, "y.txt", "next ACME-999")
	res, err = Sync(ctx, st, proj, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.New != 2 { // the amended commit and h5
		t.Fatalf("sync after rewrite = %+v", res)
	}
	if _, err := st.CommitByHash(ctx, h5); err != nil {
		t.Fatal(err)
	}

	// Read-only: hooks untouched, no fetch happened.
	if after, _ := os.ReadFile(hook); string(after) != string(hookBefore) {
		t.Fatal("repository hook was modified")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Fatal("FETCH_HEAD exists: something fetched")
	}
}

func TestSyncSinceLimitsFirstRun(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	commitFile(t, dir, "a", "old")
	pattrs, _ := json.Marshal(domain.ProjectAttrs{Slug: "p", Paths: []string{dir}})
	proj, _ := st.CreateNode(ctx, store.NewNode{Kind: domain.KindProject, Title: "p", Attrs: pattrs, CreatedBy: "test"})
	res, err := Sync(ctx, st, proj, dir, Options{Since: time.Now().Add(time.Hour)})
	if err != nil || res.New != 0 {
		t.Fatalf("since in the future = %+v, %v", res, err)
	}
	// Later runs are incremental from the cursor, not limited by Since.
	commitFile(t, dir, "b", "new")
	res, err = Sync(ctx, st, proj, dir, Options{Since: time.Now().Add(time.Hour)})
	if err != nil || res.New != 1 {
		t.Fatalf("incremental run = %+v, %v", res, err)
	}
}

func TestRelinkAddsTicketsOfWidenedPatterns(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	ctx := context.Background()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	pattrs, _ := json.Marshal(domain.ProjectAttrs{Slug: "be", Paths: []string{dir}})
	proj, err := st.CreateNode(ctx, store.NewNode{Kind: domain.KindProject, Title: "be", Attrs: pattrs, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	hLower := commitFile(t, dir, "a", "acme-236 feat: lower-case key")
	hUpper := commitFile(t, dir, "b", "ACME-250 fix: upper-case key")

	strict, _ := NewTicketMatcher([]string{`\b[A-Z][A-Z0-9]+-\d+\b`})
	if _, err := Sync(ctx, st, proj, dir, Options{Tickets: strict}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TicketByKey(ctx, "ACME-236"); err == nil {
		t.Fatal("strict pattern must not see acme-236")
	}

	wide, _ := NewTicketMatcher([]string{`\b[A-Z][A-Z0-9]+-\d+\b`, `(?i)\bacme-\d+\b`})
	res, err := Relink(ctx, st, wide)
	if err != nil {
		t.Fatal(err)
	}
	if res.Scanned != 2 || res.Commits != 1 || res.Links != 1 || res.Tickets != 1 {
		t.Fatalf("relink = %+v", res)
	}
	ticket, err := st.TicketByKey(ctx, "ACME-236")
	if err != nil {
		t.Fatal(err)
	}
	commit, err := st.CommitByHash(ctx, hLower)
	if err != nil {
		t.Fatal(err)
	}
	var a domain.CommitAttrs
	_ = json.Unmarshal(commit.Attrs, &a)
	if !slices.Equal(a.TicketKeys, []string{"ACME-236"}) {
		t.Fatalf("ticket_keys = %v", a.TicketKeys)
	}
	edges, err := st.EdgesTouching(ctx, []uuid.UUID{commit.ID}, []domain.EdgeType{domain.EdgeImplements})
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].ToID != ticket.ID {
		t.Fatalf("edges = %+v", edges)
	}
	if upper, _ := st.CommitByHash(ctx, hUpper); upper.Version != 1 {
		t.Fatalf("already linked commit was rewritten: version %d", upper.Version)
	}

	res, err = Relink(ctx, st, wide)
	if err != nil || res.Commits != 0 || res.Links != 0 || res.Tickets != 0 {
		t.Fatalf("second relink = %+v, %v", res, err)
	}
}
