package ingest_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/ingest"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// ruleExtractor turns every line starting with "RULE:" into a must
// convention quoting that line.
type ruleExtractor struct{ calls int }

func (r *ruleExtractor) Name() string { return "fake" }

func (r *ruleExtractor) Extract(_ context.Context, in extract.Input) ([]extract.Draft, error) {
	r.calls++
	var out []extract.Draft
	for _, l := range strings.Split(in.Text, "\n") {
		if rule, ok := strings.CutPrefix(l, "RULE: "); ok {
			out = append(out, extract.Draft{Kind: domain.KindConvention, Title: rule, Confidence: 0.9, Evidence: l,
				Attrs: []byte(`{"category":"commit_style","enforcement":"must"}`)})
		}
	}
	return extract.Filter(out, in), nil
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

type world struct {
	svc  *service.Service
	repo string
	ex   *ruleExtractor
	w    *queue.Worker
}

func newWorld(t *testing.T, limit int) world {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	repo := t.TempDir()
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		repo = r
	}
	_, err := svc.ApplyScan(context.Background(), []projects.Repo{{Slug: "be", Paths: []string{repo},
		Components: []projects.Component{{Path: "src/bridge"}}}})
	if err != nil {
		t.Fatal(err)
	}
	ex := &ruleExtractor{}
	w := queue.New(svc.Store(), nil)
	w.Handle(queue.TypeImportDoc, (&ingest.Extraction{Svc: svc, Extractor: ex, DailyLimit: limit}).HandleDoc)
	return world{svc: svc, repo: repo, ex: ex, w: w}
}

func drafts(t *testing.T, svc *service.Service) []service.DraftView {
	t.Helper()
	v, _, err := svc.ReviewQueue(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestImportDocsIdempotent covers and the P4 DoD: docs and ADRs become
// sources, extraction yields drafts linked to them, and re-importing
// unchanged files creates zero drafts; a changed file is re-extracted and
// only its new quotes become drafts.
func TestImportDocsIdempotent(t *testing.T) {
	w := newWorld(t, 0)
	ctx := context.Background()
	red := redact.New()
	writeFile(t, filepath.Join(w.repo, "CLAUDE.md"), "# be\nRULE: Prefix commits with the Jira key\nTOKEN=abcd1234efgh\n")
	writeFile(t, filepath.Join(w.repo, "docs", "adr", "0001-db.md"), "# ADR\nWe use PostgreSQL.\n")
	writeFile(t, filepath.Join(w.repo, "src", "bridge", "docs", "ws.md"), "RULE: Change WS actions together with the mobile app\n")
	writeFile(t, filepath.Join(w.repo, "docs", ".env.example.md"), "RULE: secret\n")
	opts := ingest.ImportOptions{Extract: true, Denylist: []string{".env*"}}

	stats, err := ingest.ImportDocs(ctx, w.svc, red, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Created != 3 || stats.Queued != 3 {
		t.Fatalf("first import = %+v", stats)
	}
	if n, err := w.w.Drain(ctx); err != nil || n != 3 {
		t.Fatalf("drained %d, %v", n, err)
	}
	got := drafts(t, w.svc)
	if len(got) != 2 {
		t.Fatalf("drafts = %d, want 2", len(got))
	}
	for _, d := range got {
		if len(d.Sources) != 1 || d.Node.Status != domain.StatusDraft || d.Node.Confidence == nil {
			t.Fatalf("draft = %+v", d)
		}
		if strings.Contains(d.Node.Title, "WS actions") && (d.Node.ComponentID == nil || d.Project != "be") {
			t.Fatalf("component doc draft must be scoped to the component: %+v", d.Node)
		}
	}
	src, err := w.svc.Store().SourceByURI(ctx, "file://"+filepath.Join(w.repo, "CLAUDE.md"))
	if err != nil || strings.Contains(src.Body, "abcd1234efgh") {
		t.Fatalf("source body must be redacted: %q, %v", src.Body, err)
	}

	// Unchanged re-import: nothing queued, no extractor call, no drafts.
	calls := w.ex.calls
	stats, err = ingest.ImportDocs(ctx, w.svc, red, opts)
	if err != nil || stats.Unchanged != 3 || stats.Queued != 0 {
		t.Fatalf("re-import = %+v, %v", stats, err)
	}
	if n, _ := w.w.Drain(ctx); n != 0 || w.ex.calls != calls || len(drafts(t, w.svc)) != 2 {
		t.Fatalf("re-import created work: %d jobs, %d calls", n, w.ex.calls-calls)
	}

	// Reject one draft, change the file: the rejected quote is not
	// re-proposed, the new rule is.
	var claudeDraft service.DraftView
	for _, d := range drafts(t, w.svc) {
		if strings.Contains(d.Node.Title, "Jira") {
			claudeDraft = d
		}
	}
	if err := w.svc.Reject(ctx, claudeDraft.Node.ID, "too obvious", service.ActorUser); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.repo, "CLAUDE.md"), "# be\nRULE: Prefix commits with the Jira key\nRULE: Never run artisan migrate without asking\n")
	stats, _ = ingest.ImportDocs(ctx, w.svc, red, opts)
	if stats.Updated != 1 || stats.Queued != 1 {
		t.Fatalf("changed import = %+v", stats)
	}
	if _, err := w.w.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, d := range drafts(t, w.svc) {
		titles = append(titles, d.Node.Title)
	}
	if len(titles) != 2 || !strings.Contains(strings.Join(titles, "|"), "artisan migrate") || strings.Contains(strings.Join(titles, "|"), "Jira") {
		t.Fatalf("drafts after change = %q", titles)
	}
}

func TestImportClaudeMemory(t *testing.T) {
	w := newWorld(t, 0)
	ctx := context.Background()
	claude := t.TempDir()
	enc := strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(w.repo)
	writeFile(t, filepath.Join(claude, "projects", enc, "memory", "commit.md"), "---\nname: x\n---\nRULE: Use Conventional Commits\n")
	writeFile(t, filepath.Join(claude, "projects", enc, "memory", "MEMORY.md"), "- index\n")
	writeFile(t, filepath.Join(claude, "projects", "-Users-x-elsewhere", "memory", "g.md"), "RULE: Answer in Russian\n")

	stats, err := ingest.ImportClaudeMemory(ctx, w.svc, redact.New(), claude, ingest.ImportOptions{Extract: true})
	if err != nil || stats.Created != 2 || stats.Queued != 2 {
		t.Fatalf("import = %+v, %v", stats, err)
	}
	if _, err := w.w.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	scoped := map[string]string{}
	for _, d := range drafts(t, w.svc) {
		scoped[d.Node.Title] = d.Project
	}
	if scoped["Use Conventional Commits"] != "be" || scoped["Answer in Russian"] != "" || len(scoped) != 2 {
		t.Fatalf("draft scopes = %v", scoped)
	}
	src, _ := w.svc.Store().SourceByURI(ctx, "file://"+filepath.Join(claude, "projects", enc, "memory", "commit.md"))
	if src.CreatedBy != "ingest:claude-memory" || src.ProjectID == nil {
		t.Fatalf("memory source = %+v", src)
	}
}

func TestDailyLimitDefersDocs(t *testing.T) {
	w := newWorld(t, 1)
	ctx := context.Background()
	writeFile(t, filepath.Join(w.repo, "CLAUDE.md"), "RULE: one\n")
	writeFile(t, filepath.Join(w.repo, "AGENTS.md"), "RULE: two\n")
	if _, err := ingest.ImportDocs(ctx, w.svc, redact.New(), ingest.ImportOptions{Extract: true}); err != nil {
		t.Fatal(err)
	}
	if n, _ := w.w.Drain(ctx); n != 2 {
		t.Fatalf("drained %d", n)
	}
	if w.ex.calls != 1 {
		t.Fatalf("extractor calls = %d, want 1 (daily_limit=1)", w.ex.calls)
	}
	// The deferred job waits for tomorrow and keeps its attempt budget.
	j, err := w.svc.Store().ClaimJob(ctx, []string{queue.TypeImportDoc})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deferred job must not be ready today: %+v, %v", j, err)
	}
	ex := &ingest.Extraction{Svc: w.svc, Extractor: extract.Noop{}, DailyLimit: 1}
	if err := ex.Reserve(ctx); err != nil {
		t.Fatalf("noop extractor is not limited: %v", err)
	}
	tomorrow := &ingest.Extraction{Svc: w.svc, Extractor: w.ex, DailyLimit: 1,
		Now: func() time.Time { return time.Now().Add(24 * time.Hour) }}
	if err := tomorrow.Reserve(ctx); err != nil {
		t.Fatalf("budget resets the next day: %v", err)
	}
}
