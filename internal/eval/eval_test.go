package eval

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/search"
	"github.com/VadimKalaskin/lore/internal/service"
)

func hits(titles ...string) search.Result {
	r := search.Result{}
	for _, t := range titles {
		r.Hits = append(r.Hits, search.Hit{ID: uuid.New(), Title: t})
	}
	return r
}

func TestScore(t *testing.T) {
	res := hits("x", "B", "y", "z", "w", "A")
	q := Query{Query: "q", Expect: []string{"a", "B"}}
	got := Score(q, res, 5)
	// B at rank 2 is within k; A at rank 6 is not.
	if got.Recall != 0.5 || got.RR != 0.5 || got.Ranks[0] != 6 || got.Ranks[1] != 2 || len(got.Top) != 5 {
		t.Fatalf("%+v", got)
	}
	// Expectations may be ids.
	idq := Query{Query: "q", Expect: []string{res.Hits[0].ID.String()}}
	if got := Score(idq, res, 5); got.Recall != 1 || got.RR != 1 {
		t.Fatalf("id match: %+v", got)
	}
	if got := Score(Query{Query: "q", Expect: []string{"missing"}}, res, 5); got.Recall != 0 || got.RR != 0 || got.Ranks[0] != 0 {
		t.Fatalf("miss: %+v", got)
	}
}

type fakeSearch map[string]search.Result

func (f fakeSearch) Search(_ context.Context, in service.SearchInput) (search.Result, error) {
	return f[in.Query], nil
}

func TestRunAggregates(t *testing.T) {
	set := Set{K: 5, Queries: []Query{
		{Query: "one", Expect: []string{"A"}},
		{Query: "two", Expect: []string{"A"}},
	}}
	degraded := hits("x", "A")
	degraded.Degraded = true
	rep, err := Run(context.Background(), fakeSearch{"one": hits("A"), "two": degraded}, set)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Recall != 1 || math.Abs(rep.MRR-0.75) > 1e-9 || rep.HitAt1 != 0.5 || rep.Degraded != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yaml")
	_ = os.WriteFile(good, []byte("queries:\n  - query: q\n    project: be\n    expect: [A]\n"), 0o644)
	s, err := Load(good)
	if err != nil || s.K != 5 || s.Queries[0].Project != "be" {
		t.Fatalf("%+v %v", s, err)
	}
	for name, body := range map[string]string{
		"empty.yaml":   "queries: []\n",
		"noexp.yaml":   "queries:\n  - query: q\n",
		"unknown.yaml": "queries:\n  - query: q\n    expected: [A]\n",
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte(body), 0o644)
		if _, err := Load(p); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestGoldenSetIsValid keeps eval/queries.yaml loadable and large enough for S5.
func TestGoldenSetIsValid(t *testing.T) {
	s, err := Load(filepath.Join("..", "..", "eval", "queries.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Queries) < 30 {
		t.Fatalf("golden set has %d queries, S5 needs 30+", len(s.Queries))
	}
}

type fakeContext struct{ md string }

func (f fakeContext) Context(context.Context, service.ContextInput) (service.ContextResult, error) {
	time.Sleep(time.Millisecond)
	return service.ContextResult{Markdown: f.md, Items: 2}, nil
}

func TestBench(t *testing.T) {
	set := Set{Queries: []Query{
		{Query: "a", Project: "be", Expect: []string{"x"}},
		{Query: "b", Project: "be", Expect: []string{"x"}},
		{Query: "c", Expect: []string{"x"}},
	}}
	cases := BenchCases(set)
	if len(cases) != 3 { // two tasks + one task-less call for be
		t.Fatalf("cases = %+v", cases)
	}
	rep, err := Bench(context.Background(), fakeContext{md: "абвгдежзий"}, cases, 2, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Calls != 6 || rep.Items != 12 || rep.MaxTokens != 3 || rep.OverBudget != 0 || rep.P95 < time.Millisecond {
		t.Fatalf("%+v", rep)
	}
}

func TestPercentile(t *testing.T) {
	var d []time.Duration
	for i := 1; i <= 100; i++ {
		d = append(d, time.Duration(i))
	}
	if percentile(d, 95) != 95 || percentile(d, 50) != 50 || percentile(d, 100) != 100 || percentile(d[:1], 95) != 1 {
		t.Fatal("percentile")
	}
}
