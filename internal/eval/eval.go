// Package eval measures search quality on the golden set eval/queries.yaml
// (recall@k, MRR; success criterion S5) and lore_context latency and size
// (S4).
package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
	"github.com/VadimKalaskin/lore/internal/service"
)

// Set is a golden query set.
type Set struct {
	K       int     `yaml:"k"`
	Queries []Query `yaml:"queries"`
}

// Query is one golden query. Expect holds exact titles or node ids, each a
// separate expectation. ExpectProject is one more expectation met by any
// node of that project (or the project node itself), for "which project
// does X" questions where every document of the project is a right answer.
type Query struct {
	Query         string   `yaml:"query"`
	Project       string   `yaml:"project"`
	Kinds         []string `yaml:"kinds"`
	Expect        []string `yaml:"expect"`
	ExpectProject string   `yaml:"expect_project"`
}

const projectPrefix = "project:"

// expectations lists what Score looks for: Expect, then ExpectProject.
func (q Query) expectations() []string {
	if q.ExpectProject == "" {
		return q.Expect
	}
	return append(slices.Clip(q.Expect), projectPrefix+q.ExpectProject)
}

// Load reads and validates a set.
func Load(path string) (Set, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Set{}, fmt.Errorf("read %s: %w", path, err)
	}
	var s Set
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return Set{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if s.K <= 0 {
		s.K = 5
	}
	if len(s.Queries) == 0 {
		return Set{}, fmt.Errorf("%s: no queries", path)
	}
	for i, q := range s.Queries {
		if strings.TrimSpace(q.Query) == "" || len(q.expectations()) == 0 {
			return Set{}, fmt.Errorf("%s: query #%d needs query and expect or expect_project", path, i+1)
		}
	}
	return s, nil
}

// Searcher is the part of the service eval needs.
type Searcher interface {
	Search(ctx context.Context, in service.SearchInput) (search.Result, error)
}

// depth is how many results are fetched per query: enough to tell "ranked
// low" from "not found at all" (usually a typo in expect).
const depth = 50

// mrrCutoff is the rank cut-off of the reported MRR (MRR@10).
const mrrCutoff = 10

// QueryResult is the outcome of one query.
type QueryResult struct {
	Query    Query
	Recall   float64
	RR       float64
	Ranks    []int    // per expectation: 1-based rank, 0 = not in the top `depth`
	Top      []string // titles of the top k results
	Degraded bool
}

// Report aggregates a run.
type Report struct {
	K        int
	Recall   float64 // mean recall@k
	MRR      float64 // mean reciprocal rank (MRR@10)
	HitAt1   float64
	Degraded int // queries answered without vectors
	Results  []QueryResult
}

// Run executes every query of the set.
func Run(ctx context.Context, s Searcher, set Set) (Report, error) {
	rep := Report{K: set.K}
	for _, q := range set.Queries {
		res, err := s.Search(ctx, service.SearchInput{Query: q.Query, Project: q.Project, Kinds: q.Kinds, Limit: depth})
		if err != nil {
			return rep, fmt.Errorf("query %q: %w", q.Query, err)
		}
		qr := Score(q, res, set.K)
		rep.Results = append(rep.Results, qr)
		rep.Recall += qr.Recall
		rep.MRR += qr.RR
		if qr.RR == 1 {
			rep.HitAt1++
		}
		if qr.Degraded {
			rep.Degraded++
		}
	}
	n := float64(len(set.Queries))
	rep.Recall /= n
	rep.MRR /= n
	rep.HitAt1 /= n
	return rep, nil
}

// Score computes recall@k and the reciprocal rank of one result list.
func Score(q Query, res search.Result, k int) QueryResult {
	expect := q.expectations()
	qr := QueryResult{Query: q, Ranks: make([]int, len(expect)), Degraded: res.Degraded}
	first := 0
	for i, h := range res.Hits {
		rank := i + 1
		if rank <= k {
			qr.Top = append(qr.Top, h.Title)
		}
		for j, e := range expect {
			if qr.Ranks[j] == 0 && matches(e, h) {
				qr.Ranks[j] = rank
				if first == 0 {
					first = rank
				}
			}
		}
	}
	found := 0
	for _, r := range qr.Ranks {
		if r > 0 && r <= k {
			found++
		}
	}
	qr.Recall = float64(found) / float64(len(expect))
	if first > 0 && first <= mrrCutoff {
		qr.RR = 1 / float64(first)
	}
	return qr
}

func matches(expect string, h search.Hit) bool {
	if slug, ok := strings.CutPrefix(expect, projectPrefix); ok {
		if h.Kind == domain.KindProject {
			return strings.EqualFold(h.Title, slug)
		}
		return h.Project != nil && strings.EqualFold(*h.Project, slug)
	}
	if id, err := uuid.Parse(expect); err == nil {
		return id == h.ID
	}
	return strings.EqualFold(strings.TrimSpace(expect), h.Title)
}

// Contexter is the part of the service the context benchmark needs.
type Contexter interface {
	Context(ctx context.Context, in service.ContextInput) (service.ContextResult, error)
}

// BenchCase is one lore_context call of the benchmark.
type BenchCase struct {
	Project string
	Task    string
}

// BenchCases derives calls from the golden set: every query with a project
// becomes a task, plus a task-less call per project.
func BenchCases(set Set) []BenchCase {
	var out []BenchCase
	seen := map[string]bool{}
	for _, q := range set.Queries {
		if q.Project == "" {
			continue
		}
		out = append(out, BenchCase{Project: q.Project, Task: q.Query})
		if !seen[q.Project] {
			seen[q.Project] = true
			out = append(out, BenchCase{Project: q.Project})
		}
	}
	return out
}

// BenchReport summarises latencies and bundle sizes.
type BenchReport struct {
	Calls         int
	P50, P95, P99 time.Duration
	Max           time.Duration
	MaxTokens     int // largest bundle, len(runes)/3
	Budget        int
	OverBudget    int // bundles larger than the budget
	Items         int // knowledge items over all measured calls
}

// Bench calls lore_context rounds times per case after one warm-up round.
func Bench(ctx context.Context, c Contexter, cases []BenchCase, rounds, budget int, detail string) (BenchReport, error) {
	if len(cases) == 0 {
		return BenchReport{}, errors.New("no benchmark cases")
	}
	rep := BenchReport{Budget: budget}
	var lat []time.Duration
	for round := 0; round <= rounds; round++ {
		for _, bc := range cases {
			start := time.Now()
			res, err := c.Context(ctx, service.ContextInput{Project: bc.Project, Task: bc.Task, MaxTokens: budget, Detail: detail})
			d := time.Since(start)
			if err != nil {
				return rep, fmt.Errorf("context %s %q: %w", bc.Project, bc.Task, err)
			}
			if round == 0 {
				continue // warm-up: connections, model load, plan cache
			}
			lat = append(lat, d)
			rep.Items += res.Items
			tokens := utf8.RuneCountInString(res.Markdown) / 3
			rep.MaxTokens = max(rep.MaxTokens, tokens)
			if tokens > budget {
				rep.OverBudget++
			}
		}
	}
	slices.Sort(lat)
	rep.Calls = len(lat)
	rep.P50, rep.P95, rep.P99 = percentile(lat, 50), percentile(lat, 95), percentile(lat, 99)
	rep.Max = lat[len(lat)-1]
	return rep, nil
}

// percentile uses the nearest-rank method on sorted durations.
func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := sort.Search(len(sorted), func(i int) bool { return (i+1)*100 >= p*len(sorted) })
	return sorted[min(i, len(sorted)-1)]
}
