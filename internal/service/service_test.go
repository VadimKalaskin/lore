package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// world is a service with two scanned projects on disk:
// be (with component src/bridge) and mobile.
type world struct {
	svc    *service.Service
	beDir  string
	mobDir string
}

func newWorld(t *testing.T, opts ...service.Option) world {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool), opts...)
	root := t.TempDir()
	w := world{svc: svc, beDir: filepath.Join(root, "be"), mobDir: filepath.Join(root, "mobile")}
	for _, d := range []string{filepath.Join(w.beDir, "src", "bridge", "routes"), filepath.Join(w.mobDir, "lib")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.ApplyScan(context.Background(), []projects.Repo{
		{Slug: "be", Paths: []string{w.beDir}, Stack: []string{"php", "laravel"}, DefaultBranch: "staging",
			Components: []projects.Component{{Path: "src/bridge", Stack: []string{"go"}}}},
		{Slug: "mobile", Paths: []string{w.mobDir}, Stack: []string{"flutter"}, DefaultBranch: "master"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func remember(t *testing.T, svc *service.Service, in service.WriteInput) uuid.UUID {
	t.Helper()
	res, err := svc.Remember(context.Background(), in, service.ActorUser)
	if err != nil {
		t.Fatalf("remember %q: %v", in.Title, err)
	}
	if res.ID == nil {
		t.Fatalf("remember %q returned duplicates %+v", in.Title, res.DuplicateCandidates)
	}
	return *res.ID
}

func TestResolveScope(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	sc, err := w.svc.ResolveScope(ctx, filepath.Join(w.beDir, "src", "bridge", "routes"))
	if err != nil {
		t.Fatal(err)
	}
	if sc.Slug() != "be" || sc.ComponentPath() != "src/bridge" || sc.RelPath != "src/bridge/routes" {
		t.Fatalf("scope = slug %q comp %q rel %q", sc.Slug(), sc.ComponentPath(), sc.RelPath)
	}
	sc, _ = w.svc.ResolveScope(ctx, w.beDir)
	if sc.Slug() != "be" || sc.Component != nil || sc.RelPath != "" {
		t.Fatalf("root scope = %+v", sc)
	}
	sc, _ = w.svc.ResolveScope(ctx, "mobile")
	if sc.Slug() != "mobile" {
		t.Fatalf("slug scope = %+v", sc)
	}
	sc, err = w.svc.ResolveScope(ctx, "/nowhere/at/all")
	if err != nil || sc.Project != nil || !sc.Unknown {
		t.Fatalf("unknown path = %+v, %v", sc, err)
	}
	// A sibling directory sharing a name prefix must not match.
	sc, _ = w.svc.ResolveScope(ctx, w.beDir+"-other")
	if sc.Project != nil {
		t.Fatalf("prefix clash matched %q", sc.Slug())
	}
	if _, err := w.svc.ResolveScope(ctx, "no-such-slug"); !errors.Is(err, service.ErrInvalid) || !strings.Contains(err.Error(), "be, mobile") {
		t.Fatalf("unknown slug err = %v", err)
	}

	// A linked worktree next to the repository belongs to its project, at the
	// same relative path, and so do its files.
	wt := w.beDir + "-ACME-7"
	gitdir := filepath.Join(w.beDir, ".git", "worktrees", "be-ACME-7")
	for _, d := range []string{gitdir, filepath.Join(wt, "src", "bridge")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, _ = w.svc.ResolveScope(ctx, filepath.Join(wt, "src", "bridge"))
	if sc.Slug() != "be" || sc.ComponentPath() != "src/bridge" {
		t.Fatalf("worktree scope = slug %q comp %q", sc.Slug(), sc.ComponentPath())
	}
	if rel, err := sc.RelativeTo(filepath.Join(wt, "src", "bridge", "ws.go")); err != nil || rel != "src/bridge/ws.go" {
		t.Fatalf("worktree file = %q, %v", rel, err)
	}
	// Claude Code worktrees live inside the repository, even after removal.
	sc, _ = w.svc.ResolveScope(ctx, filepath.Join(w.beDir, ".claude", "worktrees", "orb-1a2b", "src", "bridge"))
	if sc.Slug() != "be" || sc.ComponentPath() != "src/bridge" || sc.RelPath != "src/bridge" {
		t.Fatalf("claude worktree scope = slug %q comp %q rel %q", sc.Slug(), sc.ComponentPath(), sc.RelPath)
	}
}

func TestRememberValidationAndDuplicates(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()

	for _, in := range []service.WriteInput{
		{Kind: "commit", Title: "x"},
		{Kind: "project", Title: "x"},
		{Kind: "bogus", Title: "x"},
		{Kind: "note", Title: "  "},
		{Kind: "convention", Title: "x", Attrs: json.RawMessage(`{"category":"nope"}`)},
		{Kind: "note", Title: "x", Project: "/outside/any/project"},
		{Kind: "note", Title: "x", Links: []service.LinkInput{{Type: "belongs_to", ToID: uuid.NewString()}}},
	} {
		if _, err := w.svc.Remember(ctx, in, service.ActorUser); !errors.Is(err, service.ErrInvalid) {
			t.Errorf("remember %+v: err = %v, want ErrInvalid", in, err)
		}
	}

	id := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use goose for migrations", Project: "be"})
	res, err := w.svc.Remember(ctx, service.WriteInput{Kind: "decision", Title: "use goose for migrations ", Project: "be"}, service.ActorUser)
	if err != nil || res.ID != nil || len(res.DuplicateCandidates) != 1 || res.DuplicateCandidates[0].ID != id {
		t.Fatalf("dup = %+v, %v", res, err)
	}
	// Same title in another project is not a duplicate.
	remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use goose for migrations", Project: "mobile"})
	// force creates anyway; update_of edits the existing node.
	remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use goose for migrations", Project: "be", Force: true})
	upd := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Use goose (embedded SQL)", Body: "why", UpdateOf: id.String()})
	if upd != id {
		t.Fatalf("update_of returned %s", upd)
	}
	v, _ := w.svc.Get(ctx, id, false, true)
	if v.Node.Version != 2 || v.Node.Title != "Use goose (embedded SQL)" || v.Project == nil || *v.Project != "be" {
		t.Fatalf("after update_of: %+v", v.Node)
	}
	// update_of with a link that cannot be stored leaves the node unchanged.
	if _, err := w.svc.Remember(ctx, service.WriteInput{Kind: "decision", Title: "Use goose v3", UpdateOf: id.String(),
		Links: []service.LinkInput{{Type: "relates_to", ToID: uuid.NewString()}}}, service.ActorUser); err == nil {
		t.Fatal("update_of with a dangling link must fail")
	}
	if v, _ := w.svc.Get(ctx, id, false, true); v.Node.Version != 2 || v.Node.Title != "Use goose (embedded SQL)" {
		t.Fatalf("failed update_of changed the node: v%d %q", v.Node.Version, v.Node.Title)
	}
}

func TestRememberCreatedByAndComponentScope(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := remember(t, w.svc, service.WriteInput{
		Kind: "convention", Title: "Keep WS action names stable", Project: filepath.Join(w.beDir, "src", "bridge"),
		Attrs: json.RawMessage(`{"category":"api_contract","enforcement":"must"}`),
	})
	res, err := w.svc.Remember(ctx, service.WriteInput{Kind: "note", Title: "agent note"}, service.AgentActor("be"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := w.svc.Get(ctx, id, true, false)
	if n.Node.ComponentID == nil || n.Node.CreatedBy != "user" {
		t.Fatalf("node = %+v", n.Node)
	}
	if len(n.Edges) != 1 || n.Edges[0].Type != domain.EdgeBelongsTo || n.Edges[0].Peer == nil || n.Edges[0].Peer.Title != "src/bridge" {
		t.Fatalf("edges = %+v", n.Edges)
	}
	agent, _ := w.svc.Get(ctx, *res.ID, false, false)
	if agent.Node.CreatedBy != "agent:be" || agent.Node.ProjectID != nil {
		t.Fatalf("agent node = %+v", agent.Node)
	}
}

func TestProposeCreatesDraftAndUpdateProposal(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.svc.Propose(ctx, service.WriteInput{Kind: "note", Title: "x"}, service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("missing evidence err = %v", err)
	}
	active := remember(t, w.svc, service.WriteInput{Kind: "note", Title: "Postgres listens on 5433", Project: "be"})
	res, err := w.svc.Propose(ctx, service.WriteInput{Kind: "note", Title: "Postgres listens on 5433", Project: "be",
		Evidence: "we moved PG to 5433"}, service.AgentActor("be"))
	if err != nil || res.Status != domain.StatusDraft {
		t.Fatalf("propose = %+v, %v", res, err)
	}
	d, _ := w.svc.Get(ctx, *res.ID, false, false)
	if d.Node.UpdateOf == nil || *d.Node.UpdateOf != active || d.Node.Evidence != "we moved PG to 5433" {
		t.Fatalf("draft = %+v", d.Node)
	}
	// Drafts are invisible to search.
	sr, _ := w.svc.Search(ctx, service.SearchInput{Query: "Postgres 5433", IncludeInactive: true})
	if len(sr.Hits) != 1 || sr.Hits[0].ID != active {
		t.Fatalf("search = %+v", sr.Hits)
	}
}

func TestUpdatePatch(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Run pint", Project: "be",
		Attrs: json.RawMessage(`{"category":"code_style","rationale":"style","key":"style.php"}`)})

	patch, err := service.DecodePatch(json.RawMessage(`{"attrs":{"enforcement":"must","rationale":null},"tags":["PHP","php"]}`))
	if err != nil {
		t.Fatal(err)
	}
	n, err := w.svc.Update(ctx, id, patch, "make it strict", service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	var a domain.ConventionAttrs
	_ = json.Unmarshal(n.Attrs, &a)
	if a.Enforcement != "must" || a.Rationale != "" || a.Key != "style.php" || len(n.Tags) != 1 || n.Version != 2 {
		t.Fatalf("after patch attrs=%+v tags=%v v=%d", a, n.Tags, n.Version)
	}
	if _, err := service.DecodePatch(json.RawMessage(`{"titel":"x"}`)); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("typo err = %v", err)
	}
	bad := []string{`{"attrs":{"enforcement":"maybe"}}`, `{"status":"superseded"}`, `{"title":""}`}
	for _, b := range bad {
		p, _ := service.DecodePatch(json.RawMessage(b))
		if _, err := w.svc.Update(ctx, id, p, "r", service.ActorUser); !errors.Is(err, service.ErrInvalid) {
			t.Errorf("patch %s: err = %v", b, err)
		}
	}
	p, _ := service.DecodePatch(json.RawMessage(`{"status":"archived"}`))
	if _, err := w.svc.Update(ctx, id, p, "", service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("empty reason err = %v", err)
	}
	n, err = w.svc.Update(ctx, id, p, "obsolete", service.ActorUser)
	if err != nil || n.Status != domain.StatusArchived {
		t.Fatalf("archive = %+v, %v", n.Status, err)
	}
}

// TestScenarioA3 is scenario A3 on the service layer.
func TestScenarioA3(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	a := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Assistant transport is REST polling", Project: "be",
		Body: "The mobile assistant polls REST endpoints."})
	b, err := w.svc.Supersede(ctx, a, service.WriteInput{Title: "Assistant transport is WebSocket",
		Body: "The mobile assistant talks to assistant-gateway over a WebSocket."}, "polling is too slow", service.ActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind != domain.KindDecision || b.ProjectID == nil {
		t.Fatalf("new node must inherit kind and project: %+v", b)
	}

	sr, err := w.svc.Search(ctx, service.SearchInput{Query: "assistant transport", Project: "be"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sr.Hits) != 1 || sr.Hits[0].ID != b.ID || !sr.Degraded {
		t.Fatalf("search = %+v", sr)
	}
	sr, _ = w.svc.Search(ctx, service.SearchInput{Query: "assistant transport", IncludeInactive: true})
	if len(sr.Hits) != 2 {
		t.Fatalf("include_inactive = %+v", sr.Hits)
	}

	cr, err := w.svc.Context(ctx, service.ContextInput{Project: w.beDir, Task: "assistant transport"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cr.Markdown, b.ID.String()) || strings.Contains(cr.Markdown, a.String()) {
		t.Fatalf("context must contain only B:\n%s", cr.Markdown)
	}

	v, err := w.svc.Get(ctx, b.ID, true, true)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range v.Edges {
		if e.Type == domain.EdgeSupersedes && e.ToID == a && e.Direction == "out" && e.Peer.Status == domain.StatusSuperseded {
			found = true
		}
	}
	if !found || len(v.History) != 1 {
		t.Fatalf("get B = edges %+v history %d", v.Edges, len(v.History))
	}
	if _, err := w.svc.Supersede(ctx, a, service.WriteInput{Title: "x"}, "again", service.ActorUser); !errors.Is(err, service.ErrInvalid) {
		t.Fatalf("superseding a superseded node: %v", err)
	}
}

func TestConventionsAndContextIsolation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	conv := func(title, project, attrs string) uuid.UUID {
		return remember(t, w.svc, service.WriteInput{Kind: "convention", Title: title, Project: project, Attrs: json.RawMessage(attrs)})
	}
	global := conv("Never commit without approval", "", `{"category":"review","enforcement":"must","key":"git.approval"}`)
	jira := conv("Prefix commits with the Jira ticket", "be", `{"category":"commit_style","enforcement":"must","key":"commit.prefix"}`)
	noTests := conv("Do not write tests", "be", `{"category":"testing","enforcement":"must","key":"testing.policy"}`)
	tests := conv("Keep flutter tests green", "mobile", `{"category":"testing","enforcement":"must","key":"testing.policy"}`)
	pint := conv("Run pint on changed PHP files", "be", `{"category":"code_style","applies_to_paths":["*.php"]}`)
	bridge := conv("Bridge: keep WS action names", filepath.Join(w.beDir, "src", "bridge"), `{"category":"api_contract","enforcement":"must"}`)

	res, err := w.svc.Conventions(ctx, filepath.Join(w.beDir, "src", "bridge"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]service.ConventionView{}
	for _, c := range res.Conventions {
		got[c.ID] = c
	}
	for _, id := range []uuid.UUID{global, jira, noTests, pint, bridge} {
		if _, ok := got[id]; !ok {
			t.Errorf("missing %s in %+v", id, res.Conventions)
		}
	}
	if _, ok := got[tests]; ok {
		t.Error("mobile convention leaked into be")
	}
	if !got[pint].Conditional || got[bridge].Level != domain.LevelComponent || got[global].Level != domain.LevelGlobal {
		t.Errorf("levels: %+v", res.Conventions)
	}
	if res.Conventions[len(res.Conventions)-1].ID != pint {
		t.Errorf("should-rules go last: %+v", res.Conventions)
	}

	res, _ = w.svc.Conventions(ctx, "be", "code_style", "app/Models/User.php")
	if len(res.Conventions) != 1 || res.Conventions[0].ID != pint || res.Conventions[0].Conditional {
		t.Fatalf("path filter = %+v", res.Conventions)
	}

	mob, err := w.svc.SessionContext(ctx, filepath.Join(w.mobDir, "lib"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mob.Markdown, "Keep flutter tests green") || !strings.Contains(mob.Markdown, "Never commit without approval") ||
		strings.Contains(mob.Markdown, "Jira") || strings.Contains(mob.Markdown, "Do not write tests") {
		t.Fatalf("mobile session context:\n%s", mob.Markdown)
	}
	// Should-rules are not part of the SessionStart bundle.
	be, _ := w.svc.SessionContext(ctx, w.beDir)
	if strings.Contains(be.Markdown, "pint") || !strings.Contains(be.Markdown, "Jira") || be.Tokens > service.SessionStartTokens {
		t.Fatalf("be session context:\n%s", be.Markdown)
	}
	// Unknown cwd: globals only, no error.
	unk, err := w.svc.SessionContext(ctx, "/somewhere/else")
	if err != nil || !strings.Contains(unk.Markdown, "global knowledge only") || strings.Contains(unk.Markdown, "flutter") {
		t.Fatalf("unknown cwd = %v\n%s", err, unk.Markdown)
	}
}

func TestContextBudgetTrimsInOrder(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	long := strings.Repeat("слово word ", 40)
	remember(t, w.svc, service.WriteInput{Kind: "convention", Title: "Must rule", Project: "be",
		Attrs: json.RawMessage(`{"category":"testing","enforcement":"must"}`)})
	for i := range 5 {
		remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "Decision " + string(rune('A'+i)), Project: "be",
			Attrs: json.RawMessage(`{"decision":"` + long + `"}`), Force: true})
		remember(t, w.svc, service.WriteInput{Kind: "change", Title: "Change " + string(rune('A'+i)), Project: "be",
			Body: long, Force: true})
	}
	full, err := w.svc.Context(ctx, service.ContextInput{Project: "be"})
	if err != nil || full.Truncated {
		t.Fatalf("full = %v truncated=%v", err, full.Truncated)
	}
	small, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: 400})
	if !small.Truncated || small.Tokens > 400 || !strings.Contains(small.Markdown, "Must rule") {
		t.Fatalf("small (%d tokens):\n%s", small.Tokens, small.Markdown)
	}
	// Changes go before decisions.
	if strings.Contains(small.Markdown, "Change A") && !strings.Contains(small.Markdown, "Decision") {
		t.Fatalf("trim order wrong:\n%s", small.Markdown)
	}
	tiny, _ := w.svc.Context(ctx, service.ContextInput{Project: "be", MaxTokens: 10})
	if !strings.Contains(tiny.Markdown, "Must rule") || !strings.Contains(tiny.Markdown, "exceed max_tokens") {
		t.Fatalf("tiny:\n%s", tiny.Markdown)
	}
}

func TestRecentChangesAndAffects(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	mob, _ := w.svc.ResolveScope(ctx, "mobile")
	remember(t, w.svc, service.WriteInput{Kind: "change", Title: "Renamed WS action vocab-talk", Project: "be",
		Attrs: json.RawMessage(`{"change_type":"api_contract","breaking":true}`),
		Links: []service.LinkInput{{Type: "affects", ToID: mob.Project.ID.String()}}})
	remember(t, w.svc, service.WriteInput{Kind: "change", Title: "Internal refactor", Project: "be"})
	dec := remember(t, w.svc, service.WriteInput{Kind: "decision", Title: "WS actions are the assistant contract", Project: "be",
		Links: []service.LinkInput{{Type: "affects", ToID: mob.Project.ID.String()}}})

	c, err := w.svc.Context(ctx, service.ContextInput{Project: "mobile"})
	if err != nil {
		t.Fatal(err)
	}
	// auto: changes are one-liners that still flag BREAKING and the impact.
	if !strings.Contains(c.Markdown, "[BREAKING] Renamed WS action vocab-talk _(affects this project; id:") ||
		strings.Contains(c.Markdown, "Internal refactor") || !strings.Contains(c.Markdown, dec.String()) {
		t.Fatalf("mobile context:\n%s", c.Markdown)
	}
	c, _ = w.svc.Context(ctx, service.ContextInput{Project: "mobile", Detail: "l1"})
	if !strings.Contains(c.Markdown, "[BREAKING, api_contract] Renamed WS action vocab-talk — affects this project") {
		t.Fatalf("mobile context l1:\n%s", c.Markdown)
	}
	// Changes older than 14 days drop out.
	later := service.New(w.svc.Store(), service.WithClock(func() time.Time { return time.Now().Add(15 * 24 * time.Hour) }))
	c, _ = later.Context(ctx, service.ContextInput{Project: "mobile"})
	if strings.Contains(c.Markdown, "Renamed WS action") {
		t.Fatalf("stale change kept:\n%s", c.Markdown)
	}
}

func TestApplyScanIdempotent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	repos := []projects.Repo{
		{Slug: "be", Paths: []string{w.beDir}, Stack: []string{"php", "laravel"}, DefaultBranch: "staging",
			Components: []projects.Component{{Path: "src/bridge", Stack: []string{"go"}}}},
		{Slug: "mobile", Paths: []string{w.mobDir}, Stack: []string{"flutter"}, DefaultBranch: "main"},
	}
	changes, err := w.svc.ApplyScan(ctx, repos)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, c := range changes {
		actions[c.Name] = c.Action
	}
	if actions["be"] != "unchanged" || actions["be/src/bridge"] != "unchanged" || actions["mobile"] != "updated" {
		t.Fatalf("actions = %v", actions)
	}
}

func TestImportSourceIdempotent(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	red := redact.New()
	path := filepath.Join(w.beDir, "src", "bridge", "CLAUDE.md")
	content := []byte("# Bridge\nDB_PASSWORD=hunter2secret\nWS actions are a contract.\n")

	res, err := w.svc.ImportSource(ctx, path, content, red)
	if err != nil || res.Action != "created" || res.Redactions != 1 {
		t.Fatalf("first import = %+v, %v", res, err)
	}
	res, _ = w.svc.ImportSource(ctx, path, content, red)
	if res.Action != "unchanged" {
		t.Fatalf("second import = %+v", res)
	}
	res, _ = w.svc.ImportSource(ctx, path, append(content, []byte("More.\n")...), red)
	if res.Action != "updated" {
		t.Fatalf("changed import = %+v", res)
	}

	sr, _ := w.svc.Search(ctx, service.SearchInput{Query: "WS actions contract", Kinds: []string{"source"}})
	if len(sr.Hits) != 1 {
		t.Fatalf("search = %+v", sr.Hits)
	}
	v, _ := w.svc.Get(ctx, sr.Hits[0].ID, false, true)
	if strings.Contains(v.Node.Body, "hunter2secret") || !strings.Contains(v.Node.Body, "[REDACTED:secret_assignment]") {
		t.Fatalf("secret stored: %q", v.Node.Body)
	}
	if v.Node.Title != "CLAUDE.md · be/src/bridge" || v.Node.ComponentID == nil || len(v.History) != 2 {
		t.Fatalf("source = %q comp=%v versions=%d", v.Node.Title, v.Node.ComponentID, len(v.History))
	}
	for _, h := range v.History {
		if strings.Contains(string(h.Snapshot), "hunter2secret") {
			t.Fatal("secret in history snapshot")
		}
	}
	res, _ = w.svc.ImportSource(ctx, path, []byte{0xff, 0xfe}, red)
	if res.Action != "skipped" {
		t.Fatalf("binary import = %+v", res)
	}
}
