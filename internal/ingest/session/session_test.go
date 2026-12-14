package session

import (
	"context"
	"encoding/json"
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
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/storetest"
)

var env *storetest.Env

func TestMain(m *testing.M) { storetest.Main(m, &env) }

func jl(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func userLine(text string) string {
	return jl(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

func assistantText(text string) string {
	return jl(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
		"content": []map[string]any{{"type": "text", "text": text}}}})
}

func transcript(turns int, decision string) string {
	var lines []string
	for i := range turns {
		lines = append(lines, userLine("вопрос номер "+string(rune('a'+i))))
		lines = append(lines,
			jl(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant",
				"content": []map[string]any{{"type": "thinking", "thinking": "hmm"}, {"type": "tool_use", "name": "Bash"}}}}),
			jl(map[string]any{"type": "user", "message": map[string]any{"role": "user",
				"content": []map[string]any{{"type": "tool_result", "content": "SECRET_TOOL_OUTPUT"}}}}),
			assistantText("промежуточный ответ"),
			assistantText("финальный ответ "+string(rune('a'+i))),
		)
	}
	lines = append(lines,
		userLine(decision),
		jl(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"role": "user", "content": "meta"}}),
		userLine("<command-name>/clear</command-name>"),
		jl(map[string]any{"type": "assistant", "isSidechain": true, "message": map[string]any{"role": "assistant", "content": "subagent"}}),
		"not json at all",
		assistantText("Ок, фиксирую решение."),
	)
	return strings.Join(lines, "\n") + "\n"
}

func TestCondense(t *testing.T) {
	c, err := Condense([]byte(transcript(2, "Решили: используем pgx, а не GORM. DB_PASSWORD=hunter2secret")))
	if err != nil {
		t.Fatal(err)
	}
	if c.Turns != 3 {
		t.Fatalf("turns = %d, want 3", c.Turns)
	}
	text := c.Text()
	for _, gone := range []string{"SECRET_TOOL_OUTPUT", "промежуточный", "hmm", "subagent", "meta", "/clear"} {
		if strings.Contains(text, gone) {
			t.Errorf("condensed text keeps %q", gone)
		}
	}
	for _, kept := range []string{"вопрос номер a", "финальный ответ b", "используем pgx", "фиксирую решение"} {
		if !strings.Contains(text, kept) {
			t.Errorf("condensed text lost %q", kept)
		}
	}
}

func TestCondenseKeepsTheEndWhenTooLong(t *testing.T) {
	var lines []string
	for range 60 {
		lines = append(lines, userLine(strings.Repeat("x", 5000)))
	}
	lines = append(lines, userLine("последнее решение"))
	c, _ := Condense([]byte(strings.Join(lines, "\n")))
	text := c.Text()
	if len([]rune(text)) > maxTotalRunes || !strings.HasSuffix(text, "последнее решение") {
		t.Fatalf("len %d, suffix %q", len([]rune(text)), text[len(text)-40:])
	}
}

// quoteExtractor proposes one decision quoting the first sentence that
// starts with "Решили" and records what it was given.
type quoteExtractor struct {
	calls int
	last  extract.Input
}

func (q *quoteExtractor) Name() string { return "fake" }

func (q *quoteExtractor) Extract(_ context.Context, in extract.Input) ([]extract.Draft, error) {
	q.calls++
	q.last = in
	for _, line := range strings.Split(in.Text, "\n") {
		if i := strings.Index(line, "Решили"); i >= 0 {
			quote, _, _ := strings.Cut(line[i:], ". ")
			quote = strings.TrimSpace(quote)
			return extract.Filter([]extract.Draft{{Kind: domain.KindDecision, Title: "pgx вместо GORM", Summary: "БД через pgx, не GORM",
				Body: "Доступ к БД через pgx.", Confidence: 0.9, Evidence: quote,
				Attrs: json.RawMessage(`{"decision":"pgx"}`)}}, in), nil
		}
	}
	return nil, nil
}

type fixture struct {
	svc  *service.Service
	h    *Handler
	ex   *quoteExtractor
	repo string
	dir  string
}

func newFixture(t *testing.T, limit int) fixture {
	t.Helper()
	pool, _ := env.Fresh(t)
	svc := service.New(store.New(pool))
	repo := t.TempDir()
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		repo = r
	}
	if _, err := svc.ApplyScan(context.Background(), []projects.Repo{{Slug: "be", Paths: []string{repo}}}); err != nil {
		t.Fatal(err)
	}
	ex := &quoteExtractor{}
	h := &Handler{Extraction: &ingest.Extraction{Svc: svc, Extractor: ex, DailyLimit: limit}, MinTurns: 3}
	return fixture{svc: svc, h: h, ex: ex, repo: repo, dir: t.TempDir()}
}

func (f fixture) write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestScenarioA5 follows scenario A5 at the service level: a
// session with an explicit decision yields a decision draft with a quote;
// approving it makes it searchable; re-running the same transcript (and a
// resumed, longer one) creates no duplicate; the transcript is not stored.
func TestScenarioA5(t *testing.T) {
	f := newFixture(t, 0)
	ctx := context.Background()
	body := transcript(3, "Решили: используем pgx, а не GORM, потому что нужен контроль над SQL. DB_PASSWORD=hunter2secret")
	path := f.write(t, "s1.jsonl", body)
	job := Job{TranscriptPath: path, CWD: filepath.Join(f.repo, "src"), SessionID: "abcdef123456"}

	out, err := f.h.Process(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "extracted" || out.Result.Created != 1 {
		t.Fatalf("outcome = %+v", out)
	}
	if strings.Contains(f.ex.last.Text, "hunter2secret") || f.ex.last.SourceType != extract.SourceSession || f.ex.last.Project != "be" {
		t.Fatalf("extractor input = %+v", f.ex.last)
	}

	queue, total, err := f.svc.ReviewQueue(ctx, 10)
	if err != nil || total != 1 {
		t.Fatalf("review queue = %d, %v", total, err)
	}
	d := queue[0]
	if d.Node.Summary != "БД через pgx, не GORM" {
		t.Fatalf("draft summary = %q", d.Node.Summary)
	}
	if d.Node.Kind != domain.KindDecision || !strings.HasPrefix(d.Node.Evidence, "Решили: используем pgx") || d.Project != "be" {
		t.Fatalf("draft = %+v", d.Node)
	}
	if len(d.Sources) != 1 || d.Sources[0].SourceType != "session" || d.Sources[0].URI != "file://"+path {
		t.Fatalf("sources = %+v", d.Sources)
	}
	src, err := f.svc.Store().GetNode(ctx, d.Sources[0].ID)
	if err != nil || src.Body != "" {
		t.Fatalf("session source must not store the transcript: %q, %v", src.Body, err)
	}

	approved, err := f.svc.Approve(ctx, d.Node.ID, nil, service.ActorUser)
	if err != nil || approved.Status != domain.StatusActive {
		t.Fatalf("approve = %+v, %v", approved, err)
	}
	res, err := f.svc.Search(ctx, service.SearchInput{Query: "pgx GORM"})
	if err != nil || len(res.Hits) == 0 || res.Hits[0].ID != d.Node.ID {
		t.Fatalf("search after approve = %+v, %v", res, err)
	}

	// Same transcript again: no extractor call, no new draft.
	calls := f.ex.calls
	if out, err := f.h.Process(ctx, job); err != nil || out.Action != "unchanged" || f.ex.calls != calls {
		t.Fatalf("rerun = %+v, %v (calls %d→%d)", out, err, calls, f.ex.calls)
	}
	// Resumed session (appended lines): extracted again, the quote repeats.
	f.write(t, "s1.jsonl", body+userLine("ещё вопрос")+"\n")
	out, err = f.h.Process(ctx, job)
	if err != nil || out.Action != "extracted" || out.Result.Created != 0 || out.Result.Repeated != 1 {
		t.Fatalf("resumed = %+v, %v", out, err)
	}
	if _, total, _ := f.svc.ReviewQueue(ctx, 10); total != 0 {
		t.Fatalf("queue after resume = %d, want 0", total)
	}
}

func TestShortSessionsAndDailyLimit(t *testing.T) {
	f := newFixture(t, 1)
	ctx := context.Background()

	short := f.write(t, "short.jsonl", userLine("hi")+"\n")
	out, err := f.h.Process(ctx, Job{TranscriptPath: short, CWD: f.repo})
	if err != nil || out.Action != "short" || f.ex.calls != 0 {
		t.Fatalf("short = %+v, %v", out, err)
	}
	if _, err := f.svc.Store().SourceByURI(ctx, "file://"+short); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a skipped session must not leave a source")
	}

	a := f.write(t, "a.jsonl", transcript(3, "Решили: A."))
	b := f.write(t, "b.jsonl", transcript(3, "Решили: B."))
	if _, err := f.h.Process(ctx, Job{TranscriptPath: a, CWD: "/outside/any/project"}); err != nil {
		t.Fatal(err)
	}
	_, err = f.h.Process(ctx, Job{TranscriptPath: b, CWD: f.repo})
	var def *queue.DeferError
	if !errors.As(err, &def) || def.Until.Before(time.Now()) {
		t.Fatalf("second session over daily_limit=1 must be deferred, got %v", err)
	}
	// Session outside any project → global draft.
	drafts, _, _ := f.svc.ReviewQueue(ctx, 10)
	if len(drafts) != 1 || drafts[0].Node.ProjectID != nil {
		t.Fatalf("drafts = %+v", drafts)
	}

	if _, err := f.h.Process(ctx, Job{TranscriptPath: "relative.jsonl"}); err == nil {
		t.Fatal("relative path must fail")
	}
	// Scratch sessions are deleted after they end: nothing to do, no failure.
	if out, err := f.h.Process(ctx, Job{TranscriptPath: filepath.Join(f.dir, "missing.jsonl")}); err != nil || out.Action != "gone" {
		t.Fatalf("missing transcript = %+v, %v; want gone", out, err)
	}
}

func TestSpool(t *testing.T) {
	pool, _ := env.Fresh(t)
	st := store.New(pool)
	dir := filepath.Join(t.TempDir(), "spool")
	ctx := context.Background()
	for _, id := range []string{"s1", "../evil/s2"} {
		if err := WriteSpool(dir, Job{TranscriptPath: "/t/" + id + ".jsonl", SessionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := DrainSpool(ctx, st, dir)
	if err != nil || n != 2 {
		t.Fatalf("drained %d, %v", n, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("spool not empty: %v", left)
	}
	if n, _ := st.PendingJobs(ctx, queue.TypeExtractSession, json.RawMessage(`{"session_id":"s1"}`)); n != 1 {
		t.Fatalf("pending = %d", n)
	}
	if n, err := DrainSpool(ctx, st, filepath.Join(dir, "missing")); err != nil || n != 0 {
		t.Fatalf("missing spool dir = %d, %v", n, err)
	}
}
