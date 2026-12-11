package reviewer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/llm"
	"github.com/VadimKalaskin/lore/internal/reviewer"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

// fakeLLM answers by the first rule whose key occurs in the draft title.
type fakeLLM struct {
	mu     sync.Mutex
	rules  map[string]string
	inputs []string
}

func (f *fakeLLM) Name() string { return "fake" }

func (f *fakeLLM) Complete(_ context.Context, req llm.Request) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, req.Input)
	draft, _, _ := strings.Cut(req.Input, "</draft>")
	for _, line := range strings.Split(draft, "\n") {
		title, ok := strings.CutPrefix(line, "title: ")
		if !ok {
			continue
		}
		for k, v := range f.rules {
			if strings.Contains(title, k) {
				return []byte(v), nil
			}
		}
	}
	return nil, errors.New("fake: no rule")
}

type world struct {
	svc *service.Service
	ids map[string]uuid.UUID
}

func newWorld(t *testing.T) world {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	root := t.TempDir()
	for _, d := range []string{filepath.Join(root, "be"), filepath.Join(root, "mobile")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.ApplyScan(context.Background(), []projects.Repo{
		{Slug: "be", Paths: []string{filepath.Join(root, "be")}, Stack: []string{"php"}},
		{Slug: "mobile", Paths: []string{filepath.Join(root, "mobile")}, Stack: []string{"flutter"}},
	}); err != nil {
		t.Fatal(err)
	}
	return world{svc: svc, ids: map[string]uuid.UUID{}}
}

func (w world) remember(t *testing.T, name string, in service.WriteInput) {
	t.Helper()
	res, err := w.svc.Remember(context.Background(), in, service.ActorUser)
	if err != nil || res.ID == nil {
		t.Fatalf("remember %s: %+v %v", name, res, err)
	}
	w.ids[name] = *res.ID
}

func (w world) propose(t *testing.T, name string, in service.WriteInput) {
	t.Helper()
	in.Force = true
	if in.Evidence == "" {
		in.Evidence = "evidence for " + in.Title
	}
	res, err := w.svc.Propose(context.Background(), in, service.Actor("ingest:test"))
	if err != nil || res.ID == nil {
		t.Fatalf("propose %s: %+v %v", name, res, err)
	}
	w.ids[name] = *res.ID
}

func answer(verdict string, conf float64, extra string) string {
	return fmt.Sprintf(`{"verdict":%q,"confidence":%v,"reason":"because %s"%s}`, verdict, conf, verdict, extra)
}

func newWorker(w world, f *fakeLLM, mode string) *reviewer.Worker {
	cfg := config.DefaultReviewer()
	cfg.Mode = mode
	return &reviewer.Worker{Reviewer: &reviewer.Reviewer{Svc: w.svc, LLM: f, Model: "fake"}, Cfg: cfg}
}

// seedHistory creates past human decisions: an approved, a rejected and a
// merged draft about Redis.
func seedHistory(t *testing.T, w world) {
	ctx := context.Background()
	w.remember(t, "cache-rule", service.WriteInput{Kind: "convention", Title: "Use Redis only as a cache", Body: "Never store state in Redis.",
		Project: "be", Attrs: json.RawMessage(`{"category":"other"}`)})
	w.propose(t, "old-approved", service.WriteInput{Kind: "note", Title: "Redis runs on port 6380 in staging", Body: "staging redis", Project: "be",
		Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	w.propose(t, "old-rejected", service.WriteInput{Kind: "note", Title: "Restarted Redis today", Body: "session chatter about redis", Project: "be",
		Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	w.propose(t, "old-merged", service.WriteInput{Kind: "convention", Title: "Redis is a cache, not a database", Body: "cache only",
		Project: "be", Attrs: json.RawMessage(`{"category":"other"}`)})
	if _, err := w.svc.Approve(ctx, w.ids["old-approved"], nil, service.ActorUser); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Reject(ctx, w.ids["old-rejected"], "session chatter", service.ActorUser); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.MergeInto(ctx, w.ids["old-merged"], w.ids["cache-rule"], service.ActorUser); err != nil {
		t.Fatal(err)
	}
}

func TestReviewContextHidesJudgedAndNewer(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	seedHistory(t, w)
	w.propose(t, "judged", service.WriteInput{Kind: "note", Title: "Redis restarted after deploy", Body: "redis chatter", Project: "be",
		Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	time.Sleep(10 * time.Millisecond)
	w.propose(t, "later", service.WriteInput{Kind: "note", Title: "Redis flushed again", Body: "redis chatter later", Project: "be",
		Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	if err := w.svc.Reject(ctx, w.ids["later"], "chatter", service.ActorUser); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Reject(ctx, w.ids["judged"], "chatter", service.ActorUser); err != nil {
		t.Fatal(err)
	}
	history, err := w.svc.ClosedDrafts(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[uuid.UUID]string{}
	var judged service.ClosedDraft
	for _, c := range history {
		outcomes[c.Draft.ID] = c.Outcome
		if c.Draft.ID == w.ids["judged"] {
			judged = c
		}
	}
	if outcomes[w.ids["old-approved"]] != "approve" || outcomes[w.ids["old-rejected"]] != "reject" || outcomes[w.ids["old-merged"]] != "merge" {
		t.Fatalf("labels = %v", outcomes)
	}
	if judged.Draft.Status != domain.StatusDraft || judged.Draft.Title != "Redis restarted after deploy" {
		t.Fatalf("judged draft must be the proposed version: %+v", judged.Draft)
	}

	rc, err := w.svc.ReviewContextFor(ctx, judged.Draft, service.ReviewContextOptions{History: history, AsOf: judged.Draft.CreatedAt})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range rc.Examples {
		seen[e.Draft.Title] = true
	}
	if seen["Redis restarted after deploy"] || seen["Redis flushed again"] {
		t.Fatalf("examples leak the judged or a newer decision: %v", seen)
	}
	if !seen["Restarted Redis today"] || !seen["Redis runs on port 6380 in staging"] || !seen["Redis is a cache, not a database"] {
		t.Fatalf("examples miss past decisions: %v", seen)
	}
	for _, n := range rc.Similar {
		if n.ID == w.ids["judged"] || n.ID == w.ids["later"] {
			t.Fatalf("similar nodes leak %s", n.Title)
		}
	}
	if rc.Project != "be" || len(rc.Projects) != 2 {
		t.Fatalf("scope = %s %v", rc.Project, rc.Projects)
	}
}

func TestWorkerSuggestStoresAndRespectsBudget(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	seedHistory(t, w)
	w.propose(t, "a", service.WriteInput{Kind: "note", Title: "Alpha note", Body: "x", Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	w.propose(t, "b", service.WriteInput{Kind: "note", Title: "Beta note", Body: "y", Attrs: json.RawMessage(`{"note_type":"fact"}`)})
	f := &fakeLLM{rules: map[string]string{"Alpha": answer("reject", 0.97, ""), "Beta": `not json at all`}}
	wk := newWorker(w, f, config.ReviewerSuggest)
	wk.Cfg.DailyLimit = 1
	st, err := wk.Suggest(ctx, reviewer.SuggestOptions{Limit: 10})
	if !errors.Is(err, reviewer.ErrBudget) || st.Judged != 1 {
		t.Fatalf("budget: %+v %v", st, err)
	}
	wk.Cfg.DailyLimit = 100
	if st, err = wk.Suggest(ctx, reviewer.SuggestOptions{Limit: 10}); err != nil || st.Judged != 1 {
		t.Fatalf("second run: %+v %v", st, err)
	}
	if raw, _ := w.svc.Store().Cursor(ctx, service.ReviewerCountKey(time.Now())); raw != "2" {
		t.Fatalf("budget counter = %q", raw)
	}
	inbox, err := w.svc.ReviewInbox(ctx, service.InboxInput{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*service.Suggestion{}
	for _, it := range inbox.Items {
		got[it.Draft.Title] = it.Suggestion
	}
	if s := got["Alpha note"]; s == nil || s.Verdict != "reject" || s.Confidence != 0.97 || s.Model != "fake" || s.PromptVersion == "" {
		t.Fatalf("alpha suggestion = %+v", s)
	}
	if s := got["Beta note"]; s == nil || s.Verdict != "needs_human" || !strings.Contains(s.Reason, "invalid reviewer output") {
		t.Fatalf("beta suggestion = %+v", s)
	}
	if inbox.Verdicts["reject"] != 1 || inbox.Verdicts["needs_human"] != 1 {
		t.Fatalf("verdict counts = %v", inbox.Verdicts)
	}
	only, _ := w.svc.ReviewInbox(ctx, service.InboxInput{Verdict: "reject"})
	if len(only.Items) != 1 || only.Items[0].Draft.Title != "Alpha note" {
		t.Fatalf("verdict filter = %+v", only.Items)
	}
	// Nothing left to judge; drafts are untouched.
	if st, err := wk.Suggest(ctx, reviewer.SuggestOptions{}); err != nil || st.Judged != 0 {
		t.Fatalf("third run: %+v %v", st, err)
	}
	n, _ := w.svc.Store().GetNode(ctx, w.ids["a"])
	if n.Status != domain.StatusDraft {
		t.Fatal("a suggestion must not change the draft")
	}
	// The prompt carried the past decisions.
	if !strings.Contains(f.inputs[0], "<past_decisions") || !strings.Contains(f.inputs[0], "Restarted Redis today") {
		t.Fatalf("prompt lacks history:\n%s", f.inputs[0])
	}
}

func TestAutoModeNeverApprovesAndIsReversible(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	seedHistory(t, w)
	attrs := json.RawMessage(`{"note_type":"fact"}`)
	w.propose(t, "rej", service.WriteInput{Kind: "note", Title: "Chatter note", Body: "x", Attrs: attrs})
	w.propose(t, "app", service.WriteInput{Kind: "note", Title: "Great note", Body: "y", Attrs: attrs})
	w.propose(t, "low", service.WriteInput{Kind: "note", Title: "Unsure note", Body: "z", Attrs: attrs})
	w.propose(t, "mrg", service.WriteInput{Kind: "convention", Title: "Keep Redis a cache", Body: "Redis holds no state.",
		Project: "be", Attrs: json.RawMessage(`{"category":"other"}`)})
	w.propose(t, "scope", service.WriteInput{Kind: "note", Title: "Laravel queue note", Body: "be only", Attrs: attrs})
	target := w.ids["cache-rule"].String()
	f := &fakeLLM{rules: map[string]string{
		"Chatter":  answer("reject", 0.96, ""),
		"Great":    answer("approve", 0.99, ""),
		"Unsure":   answer("reject", 0.6, ""),
		"Keep":     answer("merge", 0.93, `,"merge_into":"`+target+`"`),
		"Laravel":  answer("rescope", 0.91, `,"rescope_to":"be"`),
		"Restarte": answer("reject", 0.99, ""),
	}}
	wk := newWorker(w, f, config.ReviewerAuto)
	if _, err := wk.Suggest(ctx, reviewer.SuggestOptions{Limit: 10}); err != nil {
		t.Fatal(err)
	}
	before, _ := w.svc.Store().GetNode(ctx, w.ids["cache-rule"])
	res, err := wk.Auto(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	applied := map[string]bool{}
	for _, r := range res {
		if r.Err != nil {
			t.Fatalf("auto %s: %v", r.Verdict, r.Err)
		}
		applied[r.DraftID] = r.Applied
	}
	status := func(name string) domain.Node {
		n, err := w.svc.Store().GetNode(ctx, w.ids[name])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if status("rej").Status != domain.StatusRejected || status("mrg").Status != domain.StatusRejected {
		t.Fatal("confident reject and merge must be applied")
	}
	if status("app").Status != domain.StatusDraft || applied[w.ids["app"].String()] {
		t.Fatal("approve must never be applied automatically")
	}
	if status("low").Status != domain.StatusDraft {
		t.Fatal("a reject below the threshold must stay a draft")
	}
	sc := status("scope")
	if sc.Status != domain.StatusDraft || sc.ProjectID == nil {
		t.Fatalf("rescope must move the draft and keep it a draft: %+v", sc)
	}
	hist, _ := w.svc.Store().History(ctx, w.ids["rej"])
	last := hist[len(hist)-1]
	if last.ChangedBy != "reviewer:fake" || !strings.HasPrefix(last.Reason, "review: reject: auto-review: because reject") {
		t.Fatalf("auto reject history = %+v", last)
	}
	// The approve verdict can be applied only by a human.
	if _, err := w.svc.ApplySuggestion(ctx, w.ids["app"], service.ApplyOptions{By: "reviewer:fake"}); err == nil {
		t.Fatal("ApplySuggestion without AllowApprove must refuse approve")
	}
	if r, err := w.svc.ApplySuggestion(ctx, w.ids["app"], service.ApplyOptions{By: service.ActorUser, AllowApprove: true}); err != nil || r.Status != domain.StatusActive {
		t.Fatalf("human apply approve: %+v %v", r, err)
	}

	hist2, err := w.svc.AutoReviewHistory(ctx, 10)
	if err != nil || hist2.Total != 3 {
		t.Fatalf("auto history = %+v %v", hist2, err)
	}
	for _, it := range hist2.Items {
		if !it.Undoable {
			t.Fatalf("%s must be undoable", it.Title)
		}
	}

	// Undo: reject → draft again; merge → target restored; rescope → back.
	if r, err := w.svc.Reopen(ctx, w.ids["rej"], "", service.ActorUser); err != nil || r.Undone != "reject" || status("rej").Status != domain.StatusDraft {
		t.Fatalf("reopen reject: %+v %v", r, err)
	}
	if r, err := w.svc.Reopen(ctx, w.ids["mrg"], "", service.ActorUser); err != nil || r.Undone != "merge" {
		t.Fatalf("reopen merge: %+v %v", r, err)
	}
	after, _ := w.svc.Store().GetNode(ctx, w.ids["cache-rule"])
	if status("mrg").Status != domain.StatusDraft || after.Body != before.Body {
		t.Fatalf("merge undo: draft %s, body %q (was %q)", status("mrg").Status, after.Body, before.Body)
	}
	edges, _ := w.svc.Store().DerivedFrom(ctx, w.ids["cache-rule"])
	if len(edges) != 0 {
		t.Fatalf("copied sources must be removed: %v", edges)
	}
	if r, err := w.svc.Reopen(ctx, w.ids["scope"], "", service.ActorUser); err != nil || r.Undone != "rescope" || status("scope").ProjectID != nil {
		t.Fatalf("undo rescope: %+v %v", r, err)
	}
	// Undone suggestions are dismissed, so auto mode does not repeat them.
	res, err = wk.Auto(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Applied {
			t.Fatalf("auto re-applied %s after undo", r.DraftID)
		}
	}
	if _, err := w.svc.Reopen(ctx, w.ids["rej"], "", service.ActorUser); err == nil {
		t.Fatal("reopening an open draft must fail")
	}
}

func TestEvalComputesMatrixWithoutWriting(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	seedHistory(t, w)
	f := &fakeLLM{rules: map[string]string{
		"port 6380":        answer("approve", 0.9, ""),
		"Restarted Redis":  answer("reject", 0.95, ""),
		"cache, not a dat": answer("reject", 0.92, ""),
	}}
	rev := &reviewer.Reviewer{Svc: w.svc, LLM: f, Model: "fake"}
	var cases int
	rep, err := reviewer.Eval(ctx, rev, reviewer.EvalOptions{Limit: 10, OnCase: func(int, int, reviewer.EvalCase) { cases++ }})
	if err != nil {
		t.Fatal(err)
	}
	if cases != 3 || len(rep.Cases) != 3 {
		t.Fatalf("cases = %d", cases)
	}
	if rep.Matrix["approve"]["approve"] != 1 || rep.Matrix["reject"]["reject"] != 1 || rep.Matrix["merge"]["reject"] != 1 {
		t.Fatalf("matrix = %v", rep.Matrix)
	}
	if rep.Pool["approve"] != 1 || rep.Pool["reject"] != 1 || rep.Pool["merge"] != 1 {
		t.Fatalf("pool = %v", rep.Pool)
	}
	for _, s := range rep.Thresholds {
		if s.Threshold == 0.9 && s.Verdict == "reject+merge" && (s.Predicted != 2 || s.Precision != 1 || s.WrongApproved != 0) {
			t.Fatalf("reject+merge@0.9 = %+v", s)
		}
	}
	if n, _ := w.svc.Store().SuggestionCounts(ctx); len(n) != 0 {
		t.Fatalf("eval must not store suggestions: %v", n)
	}
	if raw, _ := w.svc.Store().Cursor(ctx, service.ReviewerCountKey(time.Now())); raw != "" {
		t.Fatalf("eval must not touch the budget: %q", raw)
	}
}
