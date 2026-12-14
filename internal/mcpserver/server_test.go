package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/mcpserver"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var (
	env    *storetest.Env
	update = flag.Bool("update", false, "rewrite golden files in testdata/")
)

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// normalizer replaces volatile values (ids, timestamps, temp paths) with
// stable placeholders so outputs can be compared to golden files.
type normalizer struct {
	ids  map[string]string
	root string
}

var (
	uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	timeRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	dateRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
)

func (n *normalizer) str(s string) string {
	s = strings.ReplaceAll(s, n.root, "<root>")
	s = uuidRe.ReplaceAllStringFunc(s, func(id string) string {
		if p, ok := n.ids[id]; ok {
			return p
		}
		p := fmt.Sprintf("<id-%d>", len(n.ids)+1)
		n.ids[id] = p
		return p
	})
	s = timeRe.ReplaceAllString(s, "<time>")
	return dateRe.ReplaceAllString(s, "<date>")
}

func (n *normalizer) value(v any) any {
	switch x := v.(type) {
	case map[string]any:
		// Sorted keys: placeholders are numbered by first appearance, so
		// map iteration order must not decide them.
		for _, k := range slices.Sorted(maps.Keys(x)) {
			x[k] = n.value(x[k])
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = n.value(e)
		}
		return x
	case string:
		return n.str(x)
	}
	return v
}

type harness struct {
	t       *testing.T
	session *mcp.ClientSession
	norm    *normalizer
	beDir   string
	mobDir  string
	svc     *service.Service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	h := &harness{t: t, svc: svc, beDir: filepath.Join(root, "be"), mobDir: filepath.Join(root, "mobile"),
		norm: &normalizer{ids: map[string]string{}, root: root}}
	for _, d := range []string{filepath.Join(h.beDir, "src", "bridge"), filepath.Join(h.mobDir, "lib")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	_, err := svc.ApplyScan(ctx, []projects.Repo{
		{Slug: "be", Paths: []string{h.beDir}, Stack: []string{"php", "laravel"}, DefaultBranch: "staging",
			Components: []projects.Component{{Path: "src/bridge", Stack: []string{"go"}}}},
		{Slug: "mobile", Paths: []string{h.mobDir}, Stack: []string{"dart", "flutter"}, DefaultBranch: "master"},
	})
	if err != nil {
		t.Fatal(err)
	}

	server := mcpserver.New(svc, "test")
	st, ct := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "golden", Version: "1"}, nil)
	h.session, err = client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.session.Close() })
	return h
}

// golden compares v (after normalization) with testdata/<name>.json.
func (h *harness) golden(name string, v any) {
	h.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		h.t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(h.norm.value(generic)); err != nil {
		h.t.Fatal(err)
	}
	path := filepath.Join("testdata", name+".json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			h.t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			h.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatalf("%v (run go test ./internal/mcpserver -update)", err)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		h.t.Errorf("%s differs from golden file:\n--- got\n%s\n--- want\n%s", path, buf.String(), want)
	}
}

type callOut struct {
	IsError    bool `json:"is_error"`
	Structured any  `json:"structured,omitempty"`
	Text       any  `json:"text,omitempty"`
}

// call invokes a tool, records the golden result and returns structured output.
func (h *harness) call(golden, tool string, args map[string]any) map[string]any {
	h.t.Helper()
	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		h.t.Fatalf("%s: %v", tool, err)
	}
	out := callOut{IsError: res.IsError}
	var structured map[string]any
	if res.StructuredContent != nil {
		raw, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(raw, &structured)
		out.Structured = structured
	}
	for _, c := range res.Content {
		tc, ok := c.(*mcp.TextContent)
		if !ok {
			continue
		}
		// Plain JSON text duplicates structured content; keep only markdown/errors.
		if res.StructuredContent == nil || !json.Valid([]byte(tc.Text)) {
			out.Text = strings.Split(tc.Text, "\n")
		}
	}
	// Copy before normalization mutates maps in place.
	raw, _ := json.Marshal(structured)
	var keep map[string]any
	_ = json.Unmarshal(raw, &keep)
	h.golden(golden, out)
	return keep
}

func TestToolsContract(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	res, err := h.session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(res.Tools))
	for i, tl := range res.Tools {
		names[i] = tl.Name
	}
	want := "lore_activity lore_commitments lore_context lore_conventions lore_get lore_neighbors lore_propose lore_remember lore_search lore_supersede lore_update"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("tools = %s", got)
	}
	h.golden("tools_list", res.Tools)

	tpl, err := h.session.ListResourceTemplates(ctx, nil)
	if err != nil || len(tpl.ResourceTemplates) != 1 || tpl.ResourceTemplates[0].URITemplate != "lore://project/{slug}/conventions" {
		t.Fatalf("resource templates = %+v, %v", tpl, err)
	}
}

func TestToolCallsGolden(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	bridge := filepath.Join(h.beDir, "src", "bridge")
	mob, err := h.svc.ResolveScope(ctx, "mobile")
	if err != nil {
		t.Fatal(err)
	}
	mobID := mob.Project.ID.String()

	h.call("remember_global_convention", "lore_remember", map[string]any{
		"kind": "convention", "title": "Never commit or push without explicit user approval", "body": "",
		"attrs": map[string]any{"category": "review", "enforcement": "must", "key": "git.approval"},
	})
	h.call("remember_project_convention", "lore_remember", map[string]any{
		"kind": "convention", "title": "Start every commit message with the Jira ticket key", "body": "Enforced by scripts/commit-msg.",
		"project": "be", "attrs": map[string]any{"category": "commit_style", "enforcement": "must", "key": "commit.prefix",
			"examples_good": []string{"ACME-306 fix login"}},
	})
	h.call("remember_mobile_convention", "lore_remember", map[string]any{
		"kind": "convention", "title": "Keep flutter tests green", "body": "", "project": h.mobDir,
		"attrs": map[string]any{"category": "testing", "enforcement": "must", "key": "testing.policy"},
	})
	h.call("remember_path_convention", "lore_remember", map[string]any{
		"kind": "convention", "title": "Run pint --test on changed PHP files", "body": "", "project": "be",
		"attrs": map[string]any{"category": "code_style", "applies_to_paths": []string{"*.php"}},
	})
	dec := h.call("remember_decision_affects", "lore_remember", map[string]any{
		"kind": "decision", "title": "WS-экшены assistant-gateway — контракт мобильного ассистента",
		"body":    "The assistant in the mobile app depends on exact WebSocket action names and JSON shapes.",
		"project": bridge,
		"attrs":   map[string]any{"decision": "Treat WS actions as a contract; change them together with the app.", "decided_at": "2026-10-19"},
		"links":   []map[string]any{{"type": "affects", "to_id": mobID}},
	})
	decID := dec["id"].(string)
	h.call("remember_duplicate", "lore_remember", map[string]any{
		"kind": "decision", "title": "WS-экшены assistant-gateway — контракт мобильного ассистента", "body": "", "project": bridge,
	})
	h.call("remember_service_kind_error", "lore_remember", map[string]any{"kind": "commit", "title": "x", "body": ""})
	h.call("remember_unknown_project_error", "lore_remember", map[string]any{"kind": "note", "title": "x", "body": "", "project": "nope"})
	h.call("remember_bad_attrs_error", "lore_remember", map[string]any{"kind": "convention", "title": "x", "body": "",
		"attrs": map[string]any{"category": "style"}})
	h.call("remember_missing_body_error", "lore_remember", map[string]any{"kind": "note", "title": "x"})
	h.call("propose_draft", "lore_propose", map[string]any{
		"kind": "note", "title": "Bridge WS auth closes with 1008", "body": "", "project": bridge,
		"evidence": "Auth is the JWT in the first socket message (close 1008 on failure).",
	})

	h.call("search_from_mobile", "lore_search", map[string]any{"query": "какие WS actions у ассистента", "project": h.mobDir})
	h.call("conventions_component", "lore_conventions", map[string]any{"project": bridge})
	h.call("conventions_path", "lore_conventions", map[string]any{"project": "be", "path": "app/Models/User.php", "category": "code_style"})
	h.call("context_mobile", "lore_context", map[string]any{"project": filepath.Join(h.mobDir, "lib"), "task": "ассистент WS"})
	ctxOut := h.call("context_unknown_path", "lore_context", map[string]any{"project": "/not/a/repo"})
	// Clients that read only structured content (Claude Code) must still
	// receive the bundle, not just its metadata.
	if md, _ := ctxOut["markdown"].(string); !strings.Contains(md, "# Lore context") {
		t.Fatalf("lore_context structured content has no bundle: %v", ctxOut)
	}

	h.call("update_decision", "lore_update", map[string]any{"id": decID,
		"patch":  map[string]any{"tags": []string{"ws", "contract"}, "attrs": map[string]any{"consequences": "Flutter app changes ship in the same task."}},
		"reason": "add consequences"})
	h.call("update_bad_status_error", "lore_update", map[string]any{"id": decID, "patch": map[string]any{"status": "superseded"}, "reason": "x"})
	sup := h.call("supersede_decision", "lore_supersede", map[string]any{"old_id": decID,
		"new": map[string]any{"title": "WS-экшены и JSON-схемы assistant-gateway — контракт ассистента", "body": "Names and payload shapes are both contract.",
			"links": []map[string]any{{"type": "affects", "to_id": mobID}}},
		"reason": "payload shapes are part of the contract too"})
	newID := sup["new_id"].(string)
	h.call("get_with_history", "lore_get", map[string]any{"id": newID, "with_history": true})
	h.call("get_old_no_edges", "lore_get", map[string]any{"id": decID, "with_edges": false})
	h.call("search_after_supersede", "lore_search", map[string]any{"query": "WS-экшены контракт", "kinds": []string{"decision"}})
	h.call("search_include_inactive", "lore_search", map[string]any{"query": "WS-экшены контракт", "kinds": []string{"decision"}, "include_inactive": true})
	h.call("neighbors_depth2", "lore_neighbors", map[string]any{"id": newID, "depth": 2})
	h.call("neighbors_bad_depth_error", "lore_neighbors", map[string]any{"id": newID, "depth": 4})
	h.call("get_bad_id_error", "lore_get", map[string]any{"id": "42"})

	rr, err := h.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "lore://project/be/conventions"})
	if err != nil {
		t.Fatal(err)
	}
	h.golden("resource_be_conventions", strings.Split(rr.Contents[0].Text, "\n"))
	if _, err := h.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "lore://project/nope/conventions"}); err == nil {
		t.Fatal("unknown project resource must fail")
	}
}

// TestCommitmentsGolden covers kind=commitment through lore_remember and
// the lore_commitments tool (ADR-0006). Due dates are relative to today so
// overdue flags are stable; the normalizer hides the dates themselves.
func TestCommitmentsGolden(t *testing.T) {
	h := newHarness(t)
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(time.DateOnly) }
	h.call("commitment_remember", "lore_remember", map[string]any{
		"kind": "commitment", "title": "Send the Q3 report", "body": "Promised on the Monday sync.",
		"attrs": map[string]any{"counterparty": "Alice", "due": day(-2)},
	})
	h.call("commitment_remember_owed", "lore_remember", map[string]any{
		"kind": "commitment", "title": "Share the staging API keys", "body": "",
		"attrs": map[string]any{"counterparty": "Bob", "due": day(1), "direction": "owed_to_me", "origin": "chat"},
	})
	h.call("commitment_remember_project", "lore_remember", map[string]any{
		"kind": "commitment", "title": "Review the gateway PR", "body": "", "project": "be",
		"attrs": map[string]any{"counterparty": "Bob"},
	})
	h.call("commitment_remember_missing_counterparty_error", "lore_remember", map[string]any{
		"kind": "commitment", "title": "Something", "body": "",
	})

	h.call("commitments_open", "lore_commitments", map[string]any{})
	h.call("commitments_overdue_mine", "lore_commitments", map[string]any{"status": "overdue", "direction": "i_owe"})
	h.call("commitments_counterparty", "lore_commitments", map[string]any{"counterparty": "bo", "project": "mobile"})
	h.call("commitments_due_before", "lore_commitments", map[string]any{"due_before": day(0)})
	h.call("commitments_bad_status_error", "lore_commitments", map[string]any{"status": "late"})
	h.call("context_commitment_reminder", "lore_context", map[string]any{"project": h.mobDir})
	h.call("activity_no_commits", "lore_activity", map[string]any{"project": h.mobDir})
	h.call("activity_bad_days_error", "lore_activity", map[string]any{"days": 365})
}
