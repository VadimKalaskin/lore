// Package search implements hybrid knowledge search: full-text
// (russian + english tsvector) and vector (bge-m3 cosine over HNSW) results
// fused with Reciprocal Rank Fusion, plus write-time vector dedup.
package search

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/store"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// Boosts and weights.
const (
	projectBoost      = 1.3
	freshnessHalfLife = 30 * 24 * time.Hour
	// Raw imported documents are evidence, not curated knowledge: they may
	// match many queries, so they rank below the nodes extracted from them.
	sourceWeight = 0.5
	// Commits are raw history: they answer "when/what changed", rarely
	// "how do we do X", so they rank below curated knowledge.
	commitWeight = 0.5
	// commitDepth is the length of the separate commit candidate list.
	commitDepth = 10
	// rrfK is the Reciprocal Rank Fusion constant.
	rrfK = 60
	// candidatesMin is the minimum depth of each retriever's list.
	candidatesMin = 50
	// DupSimilarity is the cosine similarity at which an active node of the
	// same kind and project counts as a duplicate of a new one.
	DupSimilarity = 0.92
	// DefaultEmbedTimeout bounds the query embedding. A slow or cold Ollama
	// degrades search instead of stalling agents (S6: ≤ 2 s).
	DefaultEmbedTimeout = 1500 * time.Millisecond
)

// Query is a search request.
type Query struct {
	Text string
	// ProjectID boosts nodes of that project (and nodes that affect it);
	// other projects are still searched (S2: find decisions of project B
	// from project A).
	ProjectID       *uuid.UUID
	Kinds           []domain.Kind
	IncludeInactive bool
	// Statuses, when set, replaces the IncludeInactive status set (REST).
	Statuses []domain.Status
	// ProjectOnly keeps only nodes of ProjectID and global ones (REST).
	ProjectOnly bool
	Since       time.Time
	Limit       int
}

// Hit is one search result (contract).
type Hit struct {
	ID      uuid.UUID     `json:"id"`
	Kind    domain.Kind   `json:"kind"`
	Title   string        `json:"title"`
	Snippet string        `json:"snippet"`
	Project *string       `json:"project"`
	Status  domain.Status `json:"status"`
	Score   float64       `json:"score"`
}

// Result is a ranked list of hits.
type Result struct {
	Hits     []Hit `json:"results"`
	Degraded bool  `json:"degraded"`
}

// Searcher runs queries against the store.
type Searcher struct {
	st      *store.Store
	emb     embed.Embedder
	now     func() time.Time
	timeout time.Duration
}

// New creates a Searcher. emb may be nil (full-text only, always degraded);
// now may be nil (time.Now).
func New(st *store.Store, emb embed.Embedder, now func() time.Time) *Searcher {
	if now == nil {
		now = time.Now
	}
	return &Searcher{st: st, emb: emb, now: now, timeout: DefaultEmbedTimeout}
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}_]+`)

// ftsQuery splits free text into websearch_to_tsquery expressions for the
// russian (Cyrillic words) and english (everything else) configs, ORing all
// words: queries mix Russian and English, so requiring every word (the
// websearch default) would drop most matches; ts_rank_cd still favours
// documents matching more words. Routing by script lets each config drop
// its own stopwords.
func ftsQuery(text string) (ru, en string) {
	var ruw, enw []string
	for _, w := range wordRe.FindAllString(strings.ToLower(text), 32) {
		switch {
		case w == "or":
		case isCyrillic(w):
			ruw = append(ruw, w)
		default:
			enw = append(enw, w)
		}
	}
	return strings.Join(ruw, " or "), strings.Join(enw, " or ")
}

func isCyrillic(w string) bool {
	for _, r := range w {
		if unicode.Is(unicode.Cyrillic, r) {
			return true
		}
	}
	return false
}

// Search runs a hybrid query: full-text and vector candidates fused with
// Reciprocal Rank Fusion, then multiplied by project, freshness and source
// boosts. Without vectors (no embedder, Ollama down) it ranks the
// full-text list alone and sets Degraded.
func (s *Searcher) Search(ctx context.Context, q Query) (Result, error) {
	res := Result{Hits: []Hit{}, Degraded: s.emb == nil}
	ru, en := ftsQuery(q.Text)
	if strings.TrimSpace(q.Text) == "" {
		return res, nil
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	statuses := []string{string(domain.StatusActive)}
	if q.IncludeInactive {
		for _, st := range domain.InactiveVisible {
			statuses = append(statuses, string(st))
		}
	}
	if len(q.Statuses) > 0 {
		statuses = statuses[:0]
		for _, st := range q.Statuses {
			statuses = append(statuses, string(st))
		}
	}
	kinds := make([]string, len(q.Kinds))
	for i, k := range q.Kinds {
		kinds[i] = string(k)
	}
	depth := int32(max(q.Limit*5, candidatesMin))

	// The query embedding runs while full-text search runs.
	vecCh := make(chan string, 1)
	go func() { vecCh <- s.queryVector(ctx, q.Text) }()

	// Commits outnumber curated knowledge by an order of magnitude and would
	// fill both candidate lists on their own, so unless the caller asks for
	// kinds explicitly they get a short list of their own (and commitWeight).
	lists := []retrieval{{kinds: kinds, depth: depth}}
	if len(kinds) == 0 {
		lists = []retrieval{{kinds: curatedKinds, depth: depth}, {kinds: commitKinds, depth: commitDepth}}
	}
	for i := range lists {
		if ru == "" && en == "" {
			break
		}
		var err error
		lists[i].fts, err = s.st.Q().SearchFTS(ctx, dbq.SearchFTSParams{
			RuText: ru, EnText: en, Statuses: statuses, Kinds: lists[i].kinds, Since: q.Since, Lim: lists[i].depth,
		})
		if err != nil {
			<-vecCh
			return res, fmt.Errorf("full-text search: %w", err)
		}
	}
	vec := <-vecCh
	res.Degraded = vec == ""

	var cands []*candidate
	for _, l := range lists {
		var rows []dbq.SearchVectorRow
		if vec != "" {
			var err error
			rows, err = s.vectorRows(ctx, dbq.SearchVectorParams{
				Embedding: vec, Statuses: statuses, Kinds: l.kinds, Since: q.Since, Lim: l.depth,
			})
			if err != nil {
				return res, err
			}
		}
		cands = append(cands, fuse(l.fts, rows)...)
	}
	if q.ProjectOnly {
		cands = slices.DeleteFunc(cands, func(c *candidate) bool {
			return c.projectID != nil && (q.ProjectID == nil || *c.projectID != *q.ProjectID)
		})
	}
	if len(cands) == 0 {
		return res, nil
	}

	var affecting map[uuid.UUID]bool
	if q.ProjectID != nil {
		ids := make([]uuid.UUID, len(cands))
		for i, c := range cands {
			ids[i] = c.id
		}
		var err error
		affecting, err = s.st.AffectingProject(ctx, ids, *q.ProjectID)
		if err != nil {
			return res, err
		}
	}

	now := s.now()
	for _, c := range cands {
		score := c.rrf * s.boost(c, q.ProjectID, affecting, now)
		if c.kind == domain.KindConvention || c.kind == domain.KindDecision {
			score *= 1.22
		}
		if term := strings.ToLower(strings.TrimSpace(q.Text)); term != "" && strings.Contains(strings.ToLower(c.title), term) {
			score *= 1.45
		}
		h := Hit{
			ID: c.id, Kind: c.kind, Title: c.title, Snippet: c.snippetText(),
			Status: c.status, Score: math.Round(score*1e6) / 1e6,
		}
		if c.projectSlug != "" {
			slug := c.projectSlug
			h.Project = &slug
		}
		res.Hits = append(res.Hits, h)
	}
	slices.SortStableFunc(res.Hits, func(a, b Hit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	if len(res.Hits) > q.Limit {
		res.Hits = res.Hits[:q.Limit]
	}
	return res, nil
}

// retrieval is one full-text + vector candidate list over a set of kinds.
type retrieval struct {
	kinds []string
	depth int32
	fts   []dbq.SearchFTSRow
}

var (
	commitKinds  = []string{string(domain.KindCommit)}
	curatedKinds = func() []string {
		var out []string
		for _, k := range domain.Kinds {
			if k != domain.KindCommit {
				out = append(out, string(k))
			}
		}
		return out
	}()
)

// queryVector embeds the query for kNN. It returns "" (degraded, not an
// error) when the embedder is missing or fails.
func (s *Searcher) queryVector(ctx context.Context, text string) string {
	if s.emb == nil {
		return ""
	}
	ectx, cancel := context.WithTimeout(ctx, s.timeout)
	vec, err := embed.One(ectx, s.emb, text)
	cancel()
	if err != nil {
		return ""
	}
	return store.FormatVector(vec)
}

// vectorRows returns the nearest nodes to an embedded query.
func (s *Searcher) vectorRows(ctx context.Context, p dbq.SearchVectorParams) ([]dbq.SearchVectorRow, error) {
	rows, err := s.st.Q().SearchVector(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("vector search: %w", err)
	}
	// Iterative HNSW scans return rows in relaxed order (ADR-0002).
	slices.SortStableFunc(rows, func(a, b dbq.SearchVectorRow) int { return cmp.Compare(b.Similarity, a.Similarity) })
	return rows, nil
}

// candidate is a node found by at least one retriever.
type candidate struct {
	id          uuid.UUID
	kind        domain.Kind
	title, body string
	summary     string
	snippet     string
	// titleOnly: full-text matched the title (weight A) but not the body.
	titleOnly   bool
	status      domain.Status
	projectID   *uuid.UUID
	projectSlug string
	updatedAt   time.Time
	rrf         float64
}

// snippetText is the body headline, or the node's summary when the query
// matched only the title or there is no body to quote (ADR-0003).
func (c *candidate) snippetText() string {
	if c.summary != "" && (c.titleOnly || strings.TrimSpace(c.body) == "") {
		return c.summary
	}
	return snippet(c.snippet, c.body)
}

// fuse merges ranked lists with Reciprocal Rank Fusion:
// score(d) = Σ 1 / (rrfK + rank_i(d)), ranks starting at 1.
func fuse(fts []dbq.SearchFTSRow, vec []dbq.SearchVectorRow) []*candidate {
	byID := make(map[uuid.UUID]*candidate, len(fts)+len(vec))
	var out []*candidate
	get := func(id uuid.UUID) (*candidate, bool) {
		if c, ok := byID[id]; ok {
			return c, true
		}
		c := &candidate{id: id}
		byID[id] = c
		out = append(out, c)
		return c, false
	}
	for i, r := range fts {
		c, _ := get(r.ID)
		c.kind, c.title, c.body, c.summary, c.snippet = domain.Kind(r.Kind), r.Title, r.Body, r.Summary, r.Snippet
		c.titleOnly = !r.BodyMatch
		c.status, c.projectID, c.projectSlug, c.updatedAt = domain.Status(r.Status), r.ProjectID, r.ProjectSlug, r.UpdatedAt
		c.rrf += 1 / float64(rrfK+i+1)
	}
	for i, r := range vec {
		c, seen := get(r.ID)
		if !seen {
			c.kind, c.title, c.body, c.summary = domain.Kind(r.Kind), r.Title, r.Body, r.Summary
			c.status, c.projectID, c.projectSlug, c.updatedAt = domain.Status(r.Status), r.ProjectID, r.ProjectSlug, r.UpdatedAt
		}
		c.rrf += 1 / float64(rrfK+i+1)
	}
	return out
}

// Duplicates embeds text and returns active nodes of the same kind and
// project with cosine ≥ DupSimilarity, plus the vector so the caller can
// store it with the new node. Without a working embedder it returns
// (nil, nil, nil): dedup then relies on the title check alone.
func (s *Searcher) Duplicates(ctx context.Context, kind domain.Kind, projectID *uuid.UUID, text string) ([]store.Similar, []float32, error) {
	if s.emb == nil {
		return nil, nil, nil
	}
	ectx, cancel := context.WithTimeout(ctx, s.timeout)
	vec, err := embed.One(ectx, s.emb, text)
	cancel()
	if err != nil {
		return nil, nil, nil
	}
	sim, err := s.st.SimilarByEmbedding(ctx, kind, projectID, vec, DupSimilarity, 5)
	if err != nil {
		return nil, nil, err
	}
	return sim, vec, nil
}

func (s *Searcher) boost(c *candidate, project *uuid.UUID, affecting map[uuid.UUID]bool, now time.Time) float64 {
	b := 1.0
	if project != nil && ((c.projectID != nil && *c.projectID == *project) || affecting[c.id]) {
		b *= projectBoost
	}
	switch c.kind {
	case domain.KindChange, domain.KindPlan:
		age := now.Sub(c.updatedAt)
		if age > 0 {
			b *= math.Exp2(-float64(age) / float64(freshnessHalfLife))
		}
	case domain.KindSource:
		b *= sourceWeight
	case domain.KindCommit:
		b *= commitWeight
	}
	return b
}

func snippet(headline, body string) string {
	s := strings.Join(strings.Fields(headline), " ")
	if s == "" {
		s = strings.Join(strings.Fields(body), " ")
	}
	const maxRunes = 240
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes]) + "…"
	}
	return s
}
