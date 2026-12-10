package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// cliApp returns an app whose commands use a fresh database with project be.
func cliApp(t *testing.T) *app {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	dir := filepath.Join(t.TempDir(), "be")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplyScan(context.Background(), []projects.Repo{{Slug: "be", Paths: []string{dir}}}); err != nil {
		t.Fatal(err)
	}
	return &app{svc: svc}
}

// run executes `lore <args>` against a and returns stdout.
func run(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	// Rebind the subcommands to the test app.
	root.ResetCommands()
	root.AddCommand(newPlanCmd(a), newPromiseCmd(a))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

var idRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f-]{27}`)

func TestPromiseCLI(t *testing.T) {
	a := cliApp(t)
	ctx := context.Background()
	tomorrow := time.Now().AddDate(0, 0, 1).Format(time.DateOnly)

	out, err := run(t, a, "promise", "add", "Send", "the", "Q3", "report", "--to", "Aidos", "--due", "tomorrow")
	if err != nil || !strings.HasPrefix(out, "commitment active: ") {
		t.Fatalf("add: %q %v", out, err)
	}
	id := uuid.MustParse(idRe.FindString(out))
	n, err := a.svc.Store().GetNode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := domain.DecodeCommitment(n.Attrs)
	if n.Kind != domain.KindCommitment || n.Title != "Send the Q3 report" || n.ProjectID != nil || n.CreatedBy != "user" ||
		c.Counterparty != "Aidos" || c.Due != tomorrow || c.Direction != domain.DirectionIOwe || c.CommitmentStatus != "open" || c.Origin != "manual" {
		t.Fatalf("node %+v attrs %+v", n, c)
	}
	if n.Summary != "Aidos — Send the Q3 report — "+tomorrow {
		t.Fatalf("summary = %q", n.Summary)
	}

	out, err = run(t, a, "promise", "add", "Share the staging keys", "--to", "Marat", "--owed-to-me", "--due", "2020-01-02", "--project", "be")
	if err != nil {
		t.Fatalf("add owed-to-me: %q %v", out, err)
	}
	owed := uuid.MustParse(idRe.FindString(out))

	if _, err := run(t, a, "promise", "add", "No counterparty"); err == nil || !strings.Contains(err.Error(), `"to" not set`) {
		t.Fatalf("missing --to: %v", err)
	}
	if _, err := run(t, a, "promise", "add", "x", "--to", "y", "--due", "next week"); err == nil || !strings.Contains(err.Error(), "--due") {
		t.Fatalf("bad --due: %v", err)
	}

	out, err = run(t, a, "promise", "list", "--overdue")
	if err != nil || !strings.Contains(out, "OVERDUE") || !strings.Contains(out, "Share the staging keys") || strings.Contains(out, "Q3 report") {
		t.Fatalf("list --overdue:\n%s %v", out, err)
	}
	out, _ = run(t, a, "promise", "list", "--mine")
	if !strings.Contains(out, "Q3 report") || strings.Contains(out, "staging keys") {
		t.Fatalf("list --mine:\n%s", out)
	}

	out, err = run(t, a, "promise", "done", id.String())
	if err != nil || !strings.HasPrefix(out, "done: Send the Q3 report") {
		t.Fatalf("done: %q %v", out, err)
	}
	n, _ = a.svc.Store().GetNode(ctx, id)
	c, _ = domain.DecodeCommitment(n.Attrs)
	if c.CommitmentStatus != "done" || c.DoneAt == "" || n.Version != 2 {
		t.Fatalf("after done: v%d %+v", n.Version, c)
	}
	out, _ = run(t, a, "promise", "list", "--open")
	if strings.Contains(out, "Q3 report") {
		t.Fatalf("done promise still open:\n%s", out)
	}
	out, _ = run(t, a, "promise", "list", "--all", "--json")
	var res service.CommitmentsResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Total != 2 {
		t.Fatalf("list --all --json: %v %s", err, out)
	}

	if _, err := run(t, a, "promise", "done", owed.String(), "--cancel"); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, a, "promise", "list"); strings.Contains(out, "staging keys") {
		t.Fatalf("cancelled promise listed as open:\n%s", out)
	}
	if _, err := run(t, a, "promise", "done", "nope"); err == nil {
		t.Fatal("bad id must fail")
	}
}

func TestPlanAddCLI(t *testing.T) {
	a := cliApp(t)
	out, err := run(t, a, "plan", "add", "Move push to FCM v1", "--due", "2026-11-30", "--project", "be",
		"--step", "Service account", "--step", "Switch sender")
	if err != nil || !strings.HasPrefix(out, "plan active: ") {
		t.Fatalf("plan add: %q %v", out, err)
	}
	n, _ := a.svc.Store().GetNode(context.Background(), uuid.MustParse(idRe.FindString(out)))
	var p domain.PlanAttrs
	_ = json.Unmarshal(n.Attrs, &p)
	if n.Kind != domain.KindPlan || n.ProjectID == nil || p.PlanStatus != "active" || p.Due != "2026-11-30" ||
		len(p.Steps) != 2 || p.Steps[1].Text != "Switch sender" || p.Steps[1].Done {
		t.Fatalf("plan %+v attrs %+v", n, p)
	}
	// The same title again is a duplicate unless forced.
	if _, err := run(t, a, "plan", "add", "Move push to FCM v1", "--project", "be"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := run(t, a, "plan", "add", "Move push to FCM v1", "--project", "be", "--force"); err != nil {
		t.Fatal(err)
	}
}

func TestParseDue(t *testing.T) {
	now := time.Date(2026, 10, 19, 23, 0, 0, 0, time.Local)
	for in, want := range map[string]string{"": "", "today": "2026-10-19", "Tomorrow": "2026-10-20", "+0d": "2026-10-19",
		"+12d": "2026-10-31", "2026-12-01": "2026-12-01"} {
		if got, err := parseDue(in, now); err != nil || got != want {
			t.Errorf("parseDue(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"friday", "+d", "+-1d", "2026-13-01", "01.12.2026"} {
		if _, err := parseDue(bad, now); err == nil {
			t.Errorf("parseDue(%q) must fail", bad)
		}
	}
}
