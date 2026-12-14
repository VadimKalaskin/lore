package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/api"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var (
	env    *storetest.Env
	update = flag.Bool("update", false, "rewrite golden files in testdata/")
)

func TestMain(m *testing.M) { storetest.Main(m, &env) }

var (
	uuidRe   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	timeRe   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	dateRe   = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	cursorRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,}$`)
)

// normalizer replaces ids, times, paths and cursors with stable placeholders.
type normalizer struct {
	ids  map[string]string
	root string
}

func (n *normalizer) str(key, s string) string {
	if key == "next_cursor" && cursorRe.MatchString(s) {
		return "<cursor>"
	}
	if key == "uptime_s" {
		return "<n>"
	}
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

func (n *normalizer) value(key string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			x[k] = n.value(k, x[k])
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = n.value(key, e)
		}
		return x
	case string:
		return n.str(key, x)
	case float64:
		switch key {
		case "uptime_s", "age_days", "score", "similarity", "degree", "hidden_neighbors":
			return "<n>"
		}
	}
	return v
}

type harness struct {
	t      *testing.T
	srv    *httptest.Server
	svc    *service.Service
	norm   *normalizer
	beDir  string
	mobDir string
	ids    map[string]string // name → id
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool), service.WithExtractor("claude_cli", 30))
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	h := &harness{t: t, svc: svc, beDir: filepath.Join(root, "be"), mobDir: filepath.Join(root, "mobile"),
		norm: &normalizer{ids: map[string]string{}, root: root}, ids: map[string]string{}}
	for _, d := range []string{filepath.Join(h.beDir, "src", "bridge"), filepath.Join(h.mobDir, "lib")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.ApplyScan(context.Background(), []projects.Repo{
		{Slug: "be", Paths: []string{h.beDir}, Stack: []string{"php"}, DefaultBranch: "staging",
			Components: []projects.Component{{Path: "src/bridge", Stack: []string{"go"}}}},
		{Slug: "mobile", Paths: []string{h.mobDir}, Stack: []string{"flutter"}, DefaultBranch: "master"},
	})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.srv = httptest.NewServer(api.New(svc, log, "test").Handler())
	t.Cleanup(h.srv.Close)
	return h
}

type response struct {
	Status int
	Header http.Header
	Body   map[string]any
}

// do sends a request and decodes the JSON response.
func (h *harness) do(method, path string, body any, hdr ...string) response {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rd = strings.NewReader(b)
		default:
			raw, _ := json.Marshal(b)
			rd = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, h.srv.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := response{Status: resp.StatusCode, Header: resp.Header}
	if err := json.Unmarshal(raw, &out.Body); err != nil {
		h.t.Fatalf("%s %s: %d, not a JSON object: %s", method, path, resp.StatusCode, raw)
	}
	return out
}

// golden records status and body (normalized) in testdata/<name>.json.
func (h *harness) golden(name string, r response) {
	h.t.Helper()
	raw, _ := json.Marshal(r.Body)
	var generic any
	_ = json.Unmarshal(raw, &generic)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"status": r.Status, "body": h.norm.value("", generic)})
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
		h.t.Fatalf("%v (run go test ./internal/api -update)", err)
	}
	if !bytes.Equal(want, buf.Bytes()) {
		h.t.Errorf("%s differs from golden file:\n--- got\n%s\n--- want\n%s", path, buf.String(), want)
	}
}

func (h *harness) call(golden, method, path string, body any) response {
	h.t.Helper()
	r := h.do(method, path, body)
	h.golden(golden, r)
	return r
}

func str(v any) string { s, _ := v.(string); return s }

// seed creates conventions, decisions, a change, plans, a commit and drafts.
func (h *harness) seed() {
	h.t.Helper()
	ctx := context.Background()
	mustID := func(name string, r response) {
		h.t.Helper()
		if r.Status != http.StatusCreated {
			h.t.Fatalf("seed %s: %d %v", name, r.Status, r.Body)
		}
		h.ids[name] = str(r.Body["id"])
	}
	projectsList := h.do("GET", "/api/v1/projects", nil)
	for _, it := range projectsList.Body["items"].([]any) {
		p := it.(map[string]any)
		h.ids[str(p["slug"])] = str(p["id"])
	}
	mustID("global-commit", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Use Conventional Commits", "body": "feat(scope): …",
		"attrs": map[string]any{"category": "commit_style", "enforcement": "should", "key": "commit.prefix"},
	}))
	mustID("be-commit", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Start every commit message with the Jira ticket key", "body": "ACME-123 fix",
		"project": "be", "attrs": map[string]any{"category": "commit_style", "enforcement": "must", "key": "commit.prefix"},
	}))
	mustID("be-commit-2", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Prefix commits with the ACME ticket", "body": "same rule, second copy",
		"project": "be", "force": true, "attrs": map[string]any{"category": "commit_style", "enforcement": "must", "key": "commit.prefix"},
	}))
	mustID("be-php", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Run pint on changed PHP files", "body": "pint --test",
		"project": "be", "attrs": map[string]any{"category": "code_style", "enforcement": "should", "applies_to_paths": []string{"*.php"}},
	}))
	mustID("bridge-go", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Run go vet in the bridge", "body": "go vet ./...",
		"project": filepath.Join(h.beDir, "src", "bridge"), "attrs": map[string]any{"category": "testing", "enforcement": "must"},
	}))
	mustID("ws-decision", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "decision", "title": "WS actions of the bridge are a contract of the mobile assistant",
		"body": "Treat WS actions as a contract.\nChange them together with the app.", "project": "be",
		"attrs": map[string]any{"decided_at": time.Now().UTC().Format(time.DateOnly)}, "tags": []string{"ws"},
		"links": []map[string]string{{"type": "affects", "to_id": h.ids["mobile"]}},
	}))
	mustID("ws-change", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "change", "title": "Rename ws action chat.send to chat.message", "body": "breaking rename",
		"project": "be", "attrs": map[string]any{"change_type": "api_contract", "breaking": true},
		"links": []map[string]string{{"type": "affects", "to_id": h.ids["mobile"]}},
	}))
	mustID("plan-a", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "plan", "title": "Move push to FCM v1", "body": "legacy API shuts down", "project": "mobile",
		"attrs": map[string]any{"goal": "Stop using legacy FCM", "plan_status": "active", "due": "2020-01-31",
			"steps": []map[string]any{{"text": "Service account", "done": true}, {"text": "Switch sender", "done": false}}},
	}))
	mustID("plan-b", h.do("POST", "/api/v1/nodes", map[string]any{
		"kind": "plan", "title": "Drop the old push server", "body": "after FCM v1", "project": "mobile",
		"attrs": map[string]any{"plan_status": "idea"},
		"links": []map[string]string{{"type": "depends_on", "to_id": h.ids["plan-a"]}},
	}))
	be := uuid.MustParse(h.ids["be"])
	commit, err := h.svc.Store().CreateNode(ctx, store.NewNode{
		Kind: domain.KindCommit, Title: "ACME-306 fix ws reconnect", ProjectID: &be, CreatedBy: "ingest:git",
		Attrs: json.RawMessage(`{"hash":"a1b2c3d4e5f6","committed_at":"` + time.Now().UTC().Add(-time.Hour).Format(time.RFC3339) + `","ticket_keys":["ACME-306"]}`),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.ids["commit"] = commit.ID.String()
	src, _, err := h.svc.RecordSource(ctx, service.SourceInput{URI: "file://" + h.beDir + "/CLAUDE.md", Hash: "h1",
		SourceType: "file", Title: "CLAUDE.md · be", Actor: "ingest:docs"})
	if err != nil {
		h.t.Fatal(err)
	}
	h.ids["source"] = src.ID.String()
	draft := func(name string, in service.WriteInput) {
		in.Links = append(in.Links, service.LinkInput{Type: "derived_from", ToID: src.ID.String()})
		res, err := h.svc.Propose(ctx, in, service.Actor("ingest:docs"))
		if err != nil || res.ID == nil {
			h.t.Fatalf("propose %s: %+v %v", name, res, err)
		}
		h.ids[name] = res.ID.String()
	}
	conf := float32(0.9)
	draft("draft-note", service.WriteInput{Kind: "note", Title: "Redis is only a cache", Body: "Never store state in Redis.",
		Project: "be", Evidence: "Redis у нас только кэш", Confidence: &conf, Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	low := float32(0.6)
	draft("draft-dup", service.WriteInput{Kind: "convention", Title: "Start every commit message with the Jira key",
		Body: "dup", Project: "be", Evidence: "commits start with ACME-xxx", Confidence: &low, Force: true,
		Attrs: json.RawMessage(`{"category":"commit_style","enforcement":"must"}`)})
	draft("draft-merge", service.WriteInput{Kind: "decision", Title: "WS payloads are part of the contract",
		Body: "Payload shapes too.", Project: "be", Evidence: "payloads are contract too", Force: true})
	draft("draft-reject", service.WriteInput{Kind: "note", Title: "Some musing", Body: "noise", Evidence: "just thinking aloud",
		Attrs: json.RawMessage(`{"note_type":"fact"}`)})
}

func TestRESTReadEndpoints(t *testing.T) {
	h := newHarness(t)
	h.seed()

	h.call("meta", "GET", "/api/v1/meta", nil)
	h.call("projects", "GET", "/api/v1/projects", nil)
	h.call("projects_map", "GET", "/api/v1/projects/map", nil)
	h.call("projects_map_component", "GET", "/api/v1/projects/map?level=component", nil)
	h.call("conventions_matrix", "GET", "/api/v1/conventions/matrix", nil)
	h.call("conventions_matrix_must", "GET", "/api/v1/conventions/matrix?projects=be&enforcement=must", nil)
	h.call("conventions_be", "GET", "/api/v1/conventions?project=be&category=commit_style", nil)
	h.call("context_be", "GET", "/api/v1/context?project=be&task=ws", nil)
	h.call("plans", "GET", "/api/v1/plans", nil)
	h.call("plans_be_only", "GET", "/api/v1/plans?project=be&project_only=true", nil)
	h.call("graph_project", "GET", "/api/v1/graph?project=be", nil)
	h.call("graph_focus_depth2", "GET", "/api/v1/graph?depth=2&focus="+h.ids["ws-decision"], nil)
	h.call("graph_limit", "GET", "/api/v1/graph?limit=2&project=be", nil)
	h.call("timeline", "GET", "/api/v1/timeline?commits=items", nil)
	h.call("timeline_buckets", "GET", "/api/v1/timeline?commits=buckets&projects=be,global&kinds=commit,decision", nil)
	h.call("search_ws", "GET", "/api/v1/search?query=contract&project=mobile", nil)
	h.call("search_project_only", "GET", "/api/v1/search?query=contract&project=mobile&project_only=true", nil)
	h.call("search_statuses", "GET", "/api/v1/search?query=commits&statuses=superseded,archived", nil)
	h.call("nodes_list", "GET", "/api/v1/nodes?kinds=convention&sort=title&limit=2", nil)
	h.call("review", "GET", "/api/v1/review?sort=confidence", nil)
	h.call("review_by_kind", "GET", "/api/v1/review?kinds=convention&project=be", nil)
	h.call("node_get", "GET", "/api/v1/nodes/"+h.ids["ws-decision"], nil)
	h.call("health_report", "GET", "/api/v1/health/report", nil)

	// Cursor pagination returns every item exactly once.
	seen := map[string]bool{}
	path := "/api/v1/nodes?kinds=convention,decision,change,plan&limit=2"
	for range 10 {
		r := h.do("GET", path, nil)
		for _, it := range r.Body["items"].([]any) {
			id := str(it.(map[string]any)["id"])
			if seen[id] {
				t.Fatalf("item %s returned twice", id)
			}
			seen[id] = true
		}
		next, _ := r.Body["next_cursor"].(string)
		if next == "" {
			if total := int(r.Body["total"].(float64)); total != len(seen) {
				t.Fatalf("paged %d items, total %d", len(seen), total)
			}
			break
		}
		path = "/api/v1/nodes?kinds=convention,decision,change,plan&limit=2&cursor=" + next
	}
	if len(seen) != 9 {
		t.Fatalf("paged %d items, want 9", len(seen))
	}
}

func TestRESTNodeWrites(t *testing.T) {
	h := newHarness(t)
	h.seed()
	id := h.ids["ws-decision"]

	r := h.call("update_decision", "PATCH", "/api/v1/nodes/"+id, map[string]any{
		"patch":  map[string]any{"body": "Treat WS actions as a contract.\nChange them together with the app.\nPayloads too.", "attrs": map[string]any{"consequences": "Coupled releases"}},
		"reason": "clarified", "expected_version": 1,
	})
	if r.Status != http.StatusOK {
		t.Fatalf("update: %d %v", r.Status, r.Body)
	}
	h.call("update_version_conflict", "PATCH", "/api/v1/nodes/"+id, map[string]any{
		"patch": map[string]any{"title": "x"}, "reason": "stale edit", "expected_version": 1,
	})
	h.call("update_unknown_patch_field", "PATCH", "/api/v1/nodes/"+id, map[string]any{
		"patch": map[string]any{"titel": "x"}, "reason": "typo",
	})
	h.call("history", "GET", "/api/v1/nodes/"+id+"/history", nil)
	h.call("diff", "GET", "/api/v1/nodes/"+id+"/diff", nil)
	h.call("diff_bad_range", "GET", "/api/v1/nodes/"+id+"/diff?from=2&to=1", nil)
	h.call("supersede", "POST", "/api/v1/nodes/"+id+":supersede", map[string]any{
		"new":    map[string]any{"title": "WS actions and payloads are a contract", "body": "Names and shapes."},
		"reason": "payloads too", "expected_version": 2,
	})
	h.call("supersede_not_active", "POST", "/api/v1/nodes/"+id+":supersede", map[string]any{
		"new": map[string]any{"title": "again", "body": "b"}, "reason": "again",
	})
	h.call("archive", "POST", "/api/v1/nodes/"+h.ids["ws-change"]+":archive", map[string]any{"reason": "obsolete"})
	h.call("archive_no_reason", "POST", "/api/v1/nodes/"+h.ids["plan-b"]+":archive", map[string]any{})
	h.call("remember_duplicate", "POST", "/api/v1/nodes", map[string]any{
		"kind": "convention", "title": "Use Conventional Commits", "body": "again",
		"attrs": map[string]any{"category": "commit_style"},
	})
	h.call("remember_service_kind", "POST", "/api/v1/nodes", map[string]any{"kind": "commit", "title": "x", "body": "y"})
	h.call("get_unknown", "GET", "/api/v1/nodes/01a152b5-0000-7000-8000-000000000000", nil)
	h.call("node_unknown_action", "POST", "/api/v1/nodes/"+id+":explode", map[string]any{})
}

func TestRESTReview(t *testing.T) {
	h := newHarness(t)
	h.seed()
	h.call("approve_edit", "POST", "/api/v1/review/"+h.ids["draft-note"]+":approve", map[string]any{
		"patch": map[string]any{"title": "Redis is only a cache, never a store"}, "reason": "approved in inbox",
	})
	h.call("approve_again", "POST", "/api/v1/review/"+h.ids["draft-note"]+":approve", map[string]any{})
	h.call("merge", "POST", "/api/v1/review/"+h.ids["draft-merge"]+":merge", map[string]any{
		"into_id": h.ids["ws-decision"], "reason": "same decision",
	})
	h.call("merge_kind_mismatch", "POST", "/api/v1/review/"+h.ids["draft-dup"]+":merge", map[string]any{
		"into_id": h.ids["ws-decision"],
	})
	h.call("bulk_reject", "POST", "/api/v1/review:reject", map[string]any{
		"ids": []string{h.ids["draft-reject"], h.ids["draft-note"]}, "reason": "noise",
	})
	h.call("bulk_approve", "POST", "/api/v1/review:approve", map[string]any{"ids": []string{h.ids["draft-dup"]}})
	h.call("bulk_empty", "POST", "/api/v1/review:approve", map[string]any{"ids": []string{}})
	h.call("review_empty", "GET", "/api/v1/review", nil)
	r := h.do("GET", "/api/v1/nodes/"+h.ids["ws-decision"]+"?with_edges=true", nil)
	found := false
	for _, e := range r.Body["edges"].([]any) {
		found = found || str(e.(map[string]any)["type"]) == "derived_from"
	}
	if !found {
		t.Fatal("merge must copy derived_from edges to the target")
	}
}

// TestRESTSuggestions covers the LLM reviewer endpoints (ADR-0009): the
// suggestion in inbox items, apply (approve allowed for a human), dismiss,
// reopen of a rejected or merged draft and the auto-review history.
func TestRESTSuggestions(t *testing.T) {
	h := newHarness(t)
	h.seed()
	ctx := context.Background()
	save := func(name, verdict string, conf float64, mod func(*service.NewSuggestion)) {
		t.Helper()
		in := service.NewSuggestion{DraftID: uuid.MustParse(h.ids[name]), Verdict: verdict, Confidence: conf,
			Reason: verdict + " because the test says so", Model: "opus", PromptVersion: "test"}
		if mod != nil {
			mod(&in)
		}
		if err := h.svc.SaveSuggestion(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	title := "Redis is only a cache (reviewed)"
	save("draft-note", "approve", 0.82, func(s *service.NewSuggestion) { s.Patch = &service.Patch{Title: &title} })
	save("draft-reject", "reject", 0.97, nil)
	into := uuid.MustParse(h.ids["ws-decision"])
	save("draft-merge", "merge", 0.91, func(s *service.NewSuggestion) { s.MergeInto = &into })
	h.call("review_suggestions", "GET", "/api/v1/review", nil)
	h.call("review_verdict_filter", "GET", "/api/v1/review?verdict=merge", nil)
	h.call("review_bad_verdict", "GET", "/api/v1/review?verdict=maybe", nil)
	h.call("suggestion_apply_approve", "POST", "/api/v1/drafts/"+h.ids["draft-note"]+"/suggestion/apply", map[string]any{})
	h.call("suggestion_apply_again", "POST", "/api/v1/drafts/"+h.ids["draft-note"]+"/suggestion/apply", map[string]any{})
	h.call("suggestion_dismiss_none", "POST", "/api/v1/drafts/"+h.ids["draft-dup"]+"/suggestion/dismiss", map[string]any{})

	// The reviewer applies reject and merge itself (auto mode).
	auto := service.ApplyOptions{By: service.ReviewerActor("opus"), ReasonPrefix: service.AutoReasonPrefix}
	if _, err := h.svc.ApplySuggestion(ctx, uuid.MustParse(h.ids["draft-reject"]), auto); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySuggestion(ctx, uuid.MustParse(h.ids["draft-merge"]), auto); err != nil {
		t.Fatal(err)
	}
	h.call("review_auto_history", "GET", "/api/v1/review/auto", nil)
	h.call("reopen_reject", "POST", "/api/v1/drafts/"+h.ids["draft-reject"]+"/reopen", map[string]any{"reason": "keep it"})
	h.call("reopen_merge", "POST", "/api/v1/drafts/"+h.ids["draft-merge"]+"/reopen", map[string]any{})
	h.call("reopen_open_draft", "POST", "/api/v1/drafts/"+h.ids["draft-merge"]+"/reopen", map[string]any{})
	r := h.do("GET", "/api/v1/nodes/"+h.ids["ws-decision"], nil)
	if body := str(r.Body["node"].(map[string]any)["body"]); strings.Contains(body, "Payload shapes too.") {
		t.Fatalf("reopening a merge must restore the target body, got %q", body)
	}
	save("draft-dup", "reject", 0.5, nil)
	h.call("suggestion_dismiss", "POST", "/api/v1/drafts/"+h.ids["draft-dup"]+"/suggestion/dismiss", map[string]any{})
	h.call("review_after_dismiss", "GET", "/api/v1/review?kinds=convention", nil)
}

func TestRESTTransport(t *testing.T) {
	h := newHarness(t)
	h.golden("guard_host", h.do("GET", "/api/v1/meta", nil, "Host", "evil.example:7777"))
	h.golden("guard_origin", h.do("GET", "/api/v1/meta", nil, "Origin", "https://evil.example"))
	h.golden("unknown_route", h.do("GET", "/api/v1/nope", nil))
	r := h.do("DELETE", "/api/v1/nodes", nil)
	h.golden("method_not_allowed", r)
	if r.Header.Get("Allow") != "GET, POST" {
		t.Fatalf("Allow = %q", r.Header.Get("Allow"))
	}
	r = h.do("POST", "/api/v1/nodes", nil, "Content-Type", "text/plain")
	h.golden("no_json_content_type", r)
	big := `{"kind":"note","title":"t","body":"` + strings.Repeat("x", 1<<20) + `"}`
	h.golden("payload_too_large", h.do("POST", "/api/v1/nodes", big))
	h.golden("unknown_body_field", h.do("POST", "/api/v1/nodes", map[string]any{"kind": "note", "titel": "x"}))
	h.golden("bad_bool", h.do("GET", "/api/v1/search?query=x&include_inactive=yes", nil))
	h.golden("graph_depth3", h.do("GET", "/api/v1/graph?project=be&depth=3", nil))
	h.golden("graph_no_start", h.do("GET", "/api/v1/graph", nil))
	h.golden("timeline_bad_kind", h.do("GET", "/api/v1/timeline?kinds=note", nil))
	h.golden("unknown_project", h.do("GET", "/api/v1/plans?project=bee", nil))
	r = h.do("GET", "/api/v1/health", nil)
	if r.Status != http.StatusOK || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("health: %d, cache %q", r.Status, r.Header.Get("Cache-Control"))
	}
	h.golden("health", r)

	// The UI is served for non-API paths (placeholder or the SPA).
	resp, err := http.Get(h.srv.URL + "/graph")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("UI route: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// TestRESTCommitments covers quick-add of a commitment, the Promises tab and
// marking one done with a PATCH (ADR-0006). Dates are relative to today.
func TestRESTCommitments(t *testing.T) {
	h := newHarness(t)
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(time.DateOnly) }
	add := func(name string, body map[string]any) {
		t.Helper()
		r := h.do("POST", "/api/v1/nodes", body)
		if r.Status != http.StatusCreated {
			t.Fatalf("%s: %d %v", name, r.Status, r.Body)
		}
		h.ids[name] = str(r.Body["id"])
	}
	add("late", map[string]any{"kind": "commitment", "title": "Send the Q3 report", "body": "",
		"attrs": map[string]any{"counterparty": "Alice", "due": day(-1)}})
	add("soon", map[string]any{"kind": "commitment", "title": "Review the gateway PR", "body": "", "project": "be",
		"attrs": map[string]any{"counterparty": "Bob", "due": day(2)}})
	add("later", map[string]any{"kind": "commitment", "title": "Share the staging keys", "body": "",
		"attrs": map[string]any{"counterparty": "Bob", "due": day(30), "direction": "owed_to_me"}})
	add("nodue", map[string]any{"kind": "commitment", "title": "Call back about the offer", "body": "",
		"attrs": map[string]any{"counterparty": "HR"}})
	add("plan", map[string]any{"kind": "plan", "title": "Write the quarterly plan", "body": "",
		"attrs": map[string]any{"due": day(5)}})

	h.call("commitments_board", "GET", "/api/v1/commitments", nil)
	h.call("commitments_filtered", "GET", "/api/v1/commitments?direction=i_owe&counterparty=bo", nil)
	h.call("commitments_overdue_badge", "GET", "/api/v1/commitments?status=overdue&limit=1", nil)
	h.call("commitments_bad_direction", "GET", "/api/v1/commitments?direction=mine", nil)
	h.call("activity_empty", "GET", "/api/v1/activity?project=be&days=30", nil)
	h.call("activity_bad_days", "GET", "/api/v1/activity?days=0x", nil)
	h.call("commitment_done", "PATCH", "/api/v1/nodes/"+h.ids["late"], map[string]any{
		"patch": map[string]any{"attrs": map[string]any{"commitment_status": "done"}}, "reason": "promises: done", "expected_version": 1})
	h.call("commitments_after_done", "GET", "/api/v1/commitments?status=done", nil)
	h.call("health_report_commitments", "GET", "/api/v1/health/report", nil)
}
