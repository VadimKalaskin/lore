package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Component states reported by health endpoints.
const (
	StateOK       = "ok"
	StateDown     = "down"
	StateDisabled = "disabled"
	StateUnknown  = "unknown"
)

// WithExtractor tells the service which extractor the daemon runs and its
// daily budget, for the Health screen.
func WithExtractor(kind string, dailyLimit int) Option {
	return func(s *Service) { s.extractorKind, s.extractorLimit = kind, dailyLimit }
}

// ReviewerInfo describes the configured LLM inbox reviewer for health
// endpoints (WithReviewer).
type ReviewerInfo struct {
	Kind          string   // claude_cli, openai, anthropic or noop
	Model         string   // model name
	DailyLimit    int      // <= 0 = unlimited
	Mode          string   // suggest or auto
	AutoThreshold float64  // confidence auto mode acts on
	AutoActions   []string // verdicts auto mode may apply
}

// WithReviewer tells the service which reviewer the daemon runs, for
// /health and the Health screen.
func WithReviewer(r ReviewerInfo) Option {
	return func(s *Service) { s.reviewer = r }
}

// ReviewerCountKey is the sync_state counter of reviewer model calls on a
// local date (shared by the worker and the Health screen).
func ReviewerCountKey(now time.Time) string { return "review:count:" + now.Format(time.DateOnly) }

// Reviewer returns the configured reviewer (Kind "" = not configured).
func (s *Service) Reviewer() ReviewerInfo { return s.reviewer }

// Health components whose state comes from background probes.
const (
	ComponentOllama    = "ollama"
	ComponentExtractor = "extractor"
	ComponentReviewer  = "reviewer"
)

// ComponentState is the last probe result of one component.
type ComponentState struct {
	State     string    // StateOK or StateDown
	Detail    string    // human-readable reason, never secrets
	CheckedAt time.Time // when the probe ran
}

// SetComponentState records a probe result (the daemon probes Ollama and
// the extractor in the background; health endpoints only read the result).
func (s *Service) SetComponentState(name string, st ComponentState) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probes == nil {
		s.probes = map[string]ComponentState{}
	}
	s.probes[name] = st
}

// Component returns the last probe result and whether one exists.
func (s *Service) Component(name string) (ComponentState, bool) {
	s.probeMu.RLock()
	defer s.probeMu.RUnlock()
	st, ok := s.probes[name]
	return st, ok
}

// OllamaState is the last known Ollama state: disabled without an embedder,
// unknown until the first background probe, then ok or down.
func (s *Service) OllamaState() string {
	if s.emb == nil {
		return StateDisabled
	}
	return s.probedState(ComponentOllama)
}

// ExtractorState is disabled for the noop extractor, unknown until the first
// background probe, then ok or down.
func (s *Service) ExtractorState() string {
	if s.extractorKind == "noop" {
		return StateDisabled
	}
	return s.probedState(ComponentExtractor)
}

// ReviewerState is disabled when no reviewer is configured or it is noop,
// unknown until the first background probe, then ok or down.
func (s *Service) ReviewerState() string {
	if s.reviewer.Kind == "" || s.reviewer.Kind == "noop" {
		return StateDisabled
	}
	return s.probedState(ComponentReviewer)
}

func (s *Service) probedState(name string) string {
	if st, ok := s.Component(name); ok {
		return st.State
	}
	return StateUnknown
}

// HealthInput is GET /api/v1/health/report (docs/api.md).
type HealthInput struct {
	StaleDays int
	Limit     int
}

// SectionError replaces a report section that failed.
type SectionError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// HealthReport is the Health screen. Each section is either its value or a
// SectionError, so one slow query does not hide the rest.
type HealthReport struct {
	GeneratedAt     time.Time      `json:"generated_at"`
	Services        map[string]any `json:"services"`
	Counters        any            `json:"counters"`
	Embeddings      any            `json:"embeddings"`
	Queues          any            `json:"queues"`
	ExtractorBudget any            `json:"extractor_budget"`
	// Reviewer is the LLM inbox reviewer: mode, budget and open
	// suggestions by verdict (null when disabled).
	Reviewer       any `json:"reviewer"`
	Sync           any `json:"sync"`
	Conflicts      any `json:"conflicts"`
	Contradictions any `json:"contradictions"`
	StaleDecisions any `json:"stale_decisions"`
	// Commitments counts open and overdue promises (ADR-0006).
	Commitments any `json:"commitments"`
}

// Health report limits.
const (
	DefaultStaleDays    = 180
	defaultHealthLimit  = 50
	maxHealthLimit      = 500
	healthSectionBudget = 2 * time.Second
	syncStaleAfter      = time.Hour
)

// Report computes the Health screen; services is filled by the transport.
func (s *Service) Report(ctx context.Context, in HealthInput) (HealthReport, error) {
	if in.StaleDays == 0 {
		in.StaleDays = DefaultStaleDays
	}
	if in.StaleDays < 1 {
		return HealthReport{}, tagField(invalid("stale_days must be positive"), "stale_days")
	}
	if in.Limit == 0 {
		in.Limit = defaultHealthLimit
	}
	if in.Limit < 1 || in.Limit > maxHealthLimit {
		return HealthReport{}, tagField(invalid("limit %d is out of range 1..%d", in.Limit, maxHealthLimit), "limit")
	}
	now := s.now()
	section := func(fn func(ctx context.Context) (any, error)) any {
		sctx, cancel := context.WithTimeout(ctx, healthSectionBudget)
		defer cancel()
		v, err := fn(sctx)
		if err != nil {
			var se SectionError
			se.Error.Code, se.Error.Message = "internal", err.Error()
			return se
		}
		return v
	}
	r := HealthReport{GeneratedAt: now.UTC().Truncate(time.Second), Services: map[string]any{}}
	r.Counters = section(s.healthCounters)
	r.Embeddings = section(s.healthEmbeddings)
	r.Queues = section(func(ctx context.Context) (any, error) { return s.healthQueues(ctx, now) })
	r.ExtractorBudget = section(func(ctx context.Context) (any, error) { return s.healthBudget(ctx, now) })
	r.Reviewer = section(func(ctx context.Context) (any, error) { return s.healthReviewer(ctx, now) })
	r.Sync = section(func(ctx context.Context) (any, error) { return s.healthSync(ctx, now) })
	r.Conflicts = section(func(ctx context.Context) (any, error) { return s.healthConflicts(ctx, in.Limit) })
	r.Contradictions = section(func(ctx context.Context) (any, error) { return s.healthContradictions(ctx, in.Limit) })
	r.StaleDecisions = section(func(ctx context.Context) (any, error) { return s.healthStale(ctx, now, in) })
	r.Commitments = section(s.healthCommitments)
	return r, nil
}

func (s *Service) healthCommitments(ctx context.Context) (any, error) {
	open, err := s.Commitments(ctx, CommitmentsInput{Status: domain.CommitmentOpen, Limit: 1})
	if err != nil {
		return nil, err
	}
	overdue, err := s.OverdueCommitments(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]int{"open": open.Total, "overdue": overdue}, nil
}

func (s *Service) healthCounters(ctx context.Context) (any, error) {
	nodes, err := s.st.NodeCounts(ctx)
	if err != nil {
		return nil, err
	}
	edges, err := s.st.EdgeCounts(ctx)
	if err != nil {
		return nil, err
	}
	drafts, err := s.st.CountDrafts(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"nodes": nodes, "edges": edges, "drafts_pending": drafts}, nil
}

func (s *Service) healthEmbeddings(ctx context.Context) (any, error) {
	counts, err := s.st.EmbeddingCounts(ctx)
	if err != nil {
		return nil, err
	}
	oldest, err := s.st.OldestPendingEmbedding(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pending": counts["pending"], "done": counts["done"], "failed": counts["failed"], "oldest_pending_at": utcPtr(oldest),
	}, nil
}

// QueueStat is one job type in the Health report.
type QueueStat struct {
	Type           string     `json:"type"`
	Queued         int        `json:"queued"`
	Running        int        `json:"running"`
	Failed         int        `json:"failed"`
	Done24h        int        `json:"done_24h"`
	OldestQueuedAt *time.Time `json:"oldest_queued_at"`
	LastError      *string    `json:"last_error"`
}

func (s *Service) healthQueues(ctx context.Context, now time.Time) (any, error) {
	rows, err := s.st.JobStats(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	out := make([]QueueStat, 0, len(rows))
	for _, r := range rows {
		q := QueueStat{Type: r.Type, Queued: int(r.Queued), Running: int(r.Running), Failed: int(r.Failed), Done24h: int(r.DoneRecent)}
		if r.OldestQueued.Year() > 1970 {
			t := r.OldestQueued.UTC()
			q.OldestQueuedAt = &t
		}
		if r.LastError != "" {
			e := r.LastError
			q.LastError = &e
		}
		out = append(out, q)
	}
	return out, nil
}

func (s *Service) healthBudget(ctx context.Context, now time.Time) (any, error) {
	if s.extractorLimit <= 0 {
		return nil, nil
	}
	// Same counter key as internal/ingest (local date).
	raw, err := s.st.Cursor(ctx, "extract:count:"+now.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	used, _ := strconv.Atoi(raw)
	return map[string]int{"used_today": used, "daily_limit": s.extractorLimit}, nil
}

// ReviewerHealth is the reviewer section of the Health report.
type ReviewerHealth struct {
	Type          string         `json:"type"`
	Model         string         `json:"model"`
	Mode          string         `json:"mode"`
	AutoThreshold float64        `json:"auto_threshold"`
	UsedToday     int            `json:"used_today"`
	DailyLimit    int            `json:"daily_limit"`
	Pending       map[string]int `json:"pending"`
}

func (s *Service) healthReviewer(ctx context.Context, now time.Time) (any, error) {
	r := s.reviewer
	if r.Kind == "" || r.Kind == "noop" {
		return nil, nil
	}
	raw, err := s.st.Cursor(ctx, ReviewerCountKey(now))
	if err != nil {
		return nil, err
	}
	used, _ := strconv.Atoi(raw)
	pending, err := s.st.SuggestionCounts(ctx)
	if err != nil {
		return nil, err
	}
	return ReviewerHealth{Type: r.Kind, Model: r.Model, Mode: r.Mode, AutoThreshold: r.AutoThreshold,
		UsedToday: used, DailyLimit: r.DailyLimit, Pending: pending}, nil
}

// SyncStamp is the time of the last sync of one kind.
type SyncStamp struct {
	Cursor    string    `json:"cursor,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SyncRow is the sync state of one project path.
type SyncRow struct {
	Project   string     `json:"project"`
	ProjectID uuid.UUID  `json:"project_id"`
	Path      string     `json:"path"`
	Git       *SyncStamp `json:"git"`
	Docs      *SyncStamp `json:"docs"`
	Stale     bool       `json:"stale"`
}

func (s *Service) healthSync(ctx context.Context, now time.Time) (any, error) {
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	states, err := s.st.SyncStates(ctx, "git:")
	if err != nil {
		return nil, err
	}
	git := map[string]store.SyncState{}
	for _, st := range states {
		git[strings.TrimPrefix(st.Source, "git:")] = st
	}
	sources, err := s.st.SourceUpdates(ctx)
	if err != nil {
		return nil, err
	}
	out := []SyncRow{}
	for _, p := range cat.projects {
		for _, path := range cat.attrs[p.ID].Paths {
			row := SyncRow{Project: cat.slug[p.ID], ProjectID: p.ID, Path: path}
			if st, ok := git[path]; ok {
				row.Git = &SyncStamp{Cursor: shortCursor(st.Cursor), UpdatedAt: st.UpdatedAt.UTC()}
				row.Stale = now.Sub(st.UpdatedAt) > syncStaleAfter
			}
			prefix := "file://" + strings.TrimSuffix(path, "/") + "/"
			for _, src := range sources {
				if strings.HasPrefix(src.Uri, prefix) && (row.Docs == nil || src.UpdatedAt.After(row.Docs.UpdatedAt)) {
					row.Docs = &SyncStamp{UpdatedAt: src.UpdatedAt.UTC()}
				}
			}
			out = append(out, row)
		}
	}
	return out, nil
}

// shortCursor shows a git cursor (a JSON set of ref tips) as its first
// short hash, or the raw value when it has another shape.
func shortCursor(raw string) string {
	var c struct {
		Tips []string `json:"tips"`
	}
	if json.Unmarshal([]byte(raw), &c) == nil {
		if len(c.Tips) == 0 {
			return ""
		}
		tip := c.Tips[0]
		if len(tip) > 7 {
			tip = tip[:7]
		}
		if len(c.Tips) > 1 {
			tip += " +" + strconv.Itoa(len(c.Tips)-1)
		}
		return tip
	}
	return raw
}

// HealthConflict is a convention clash with its nodes.
type HealthConflict struct {
	Category domain.Category `json:"category"`
	Key      string          `json:"key"`
	Level    domain.Level    `json:"level"`
	Project  *string         `json:"project"`
	Nodes    []Peer          `json:"nodes"`
}

// Listed is a bounded list with its full size.
type Listed[T any] struct {
	Total int `json:"total"`
	Items []T `json:"items"`
}

func (s *Service) healthConflicts(ctx context.Context, limit int) (any, error) {
	conflicts, err := s.ConventionConflicts(ctx)
	if err != nil {
		return nil, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	out := Listed[HealthConflict]{Total: len(conflicts), Items: []HealthConflict{}}
	for _, cf := range conflicts {
		if len(out.Items) == limit {
			break
		}
		nodes, err := s.st.GetNodes(ctx, cf.IDs)
		if err != nil {
			return nil, err
		}
		hc := HealthConflict{Category: cf.Category, Key: cf.Key, Level: cf.Level, Nodes: []Peer{}}
		for _, n := range nodes {
			hc.Nodes = append(hc.Nodes, Peer{ID: n.ID, Kind: n.Kind, Title: n.Title, Status: n.Status})
			if hc.Project == nil {
				hc.Project = cat.slugOf(n.ProjectID)
			}
		}
		out.Items = append(out.Items, hc)
	}
	return out, nil
}

// ContradictionEnd is one side of a contradicts edge.
type ContradictionEnd struct {
	Peer
	Project *string `json:"project"`
}

// Contradiction is a contradicts edge between two active nodes.
type Contradiction struct {
	EdgeID    uuid.UUID        `json:"edge_id"`
	CreatedAt time.Time        `json:"created_at"`
	CreatedBy string           `json:"created_by"`
	A         ContradictionEnd `json:"a"`
	B         ContradictionEnd `json:"b"`
}

func (s *Service) healthContradictions(ctx context.Context, limit int) (any, error) {
	edges, err := s.st.EdgesOfType(ctx, domain.EdgeContradicts)
	if err != nil {
		return nil, err
	}
	out := Listed[Contradiction]{Items: []Contradiction{}}
	if len(edges) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, 2*len(edges))
	for _, e := range edges {
		ids = append(ids, e.FromID, e.ToID)
	}
	nodes, err := s.st.GetNodes(ctx, ids)
	if err != nil {
		return nil, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]domain.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	end := func(n domain.Node) ContradictionEnd {
		return ContradictionEnd{Peer: Peer{ID: n.ID, Kind: n.Kind, Title: n.Title, Status: n.Status}, Project: cat.slugOf(n.ProjectID)}
	}
	for _, e := range edges {
		a, b := byID[e.FromID], byID[e.ToID]
		if a.Status != domain.StatusActive || b.Status != domain.StatusActive {
			continue
		}
		out.Total++
		if len(out.Items) < limit {
			out.Items = append(out.Items, Contradiction{EdgeID: e.ID, CreatedAt: e.CreatedAt, CreatedBy: e.CreatedBy, A: end(a), B: end(b)})
		}
	}
	return out, nil
}

// StaleDecision is an active decision not touched for stale_days.
type StaleDecision struct {
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Project   *string   `json:"project"`
	UpdatedAt time.Time `json:"updated_at"`
	AgeDays   int       `json:"age_days"`
}

func (s *Service) healthStale(ctx context.Context, now time.Time, in HealthInput) (any, error) {
	before := now.Add(-time.Duration(in.StaleDays) * 24 * time.Hour)
	f := store.NodeFilter{
		Kinds: []domain.Kind{domain.KindDecision}, Statuses: []domain.Status{domain.StatusActive},
		UpdatedBefore: &before, Sort: store.SortUpdatedAsc, Limit: in.Limit,
	}
	total, err := s.st.CountNodes(ctx, f)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.ListNodes(ctx, f)
	if err != nil {
		return nil, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]StaleDecision, 0, len(rows))
	for _, r := range rows {
		items = append(items, StaleDecision{
			ID: r.ID, Title: r.Title, Project: cat.slugOf(r.ProjectID), UpdatedAt: r.UpdatedAt.UTC(),
			AgeDays: int(now.Sub(r.UpdatedAt).Hours() / 24),
		})
	}
	return map[string]any{"total": total, "stale_days": in.StaleDays, "items": items}, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
