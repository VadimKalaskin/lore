package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// Read models for the web UI (P5, ADR-0005). Row types are aliases of the
// generated ones so that the service layer does not import dbq.
type (
	// ListItem is a node without body (lists, kanban, timeline).
	ListItem = dbq.ListNodePageRow
	// GraphRow is a compact node for graph rendering.
	GraphRow = dbq.GraphNodesRow
	// ProjectCount is the number of nodes of a kind and status in a project.
	ProjectCount = dbq.CountNodesByProjectRow
	// JobStat summarises one ingest_jobs type.
	JobStat = dbq.JobStatsRow
	// SyncState is one sync_state row.
	SyncState = dbq.SyncState
	// SourceUpdate is the uri and last change of an imported document.
	SourceUpdate = dbq.SourceUpdatesRow
	// CommitCount is the number of commits of a project in a time range.
	CommitCount = dbq.TimelineCommitCountsRow
	// CommitBucket is the number of commits of a project in one bucket.
	CommitBucket = dbq.TimelineCommitBucketsRow
	// TimelineCommit is a commit item of the timeline.
	TimelineCommit = dbq.TimelineCommitsRow
	// AffectsEdge is an affects edge with facts about both ends.
	AffectsEdge = dbq.AffectsEdgesRow
	// DraftDuplicate is an active node similar to a draft.
	DraftDuplicate = dbq.DraftDuplicatesRow
	// RecentCommit is a commit row for the team activity digest.
	RecentCommit = dbq.RecentCommitsRow
)

// Sort orders of ListNodes.
const (
	SortUpdatedDesc = "updated_at"
	SortUpdatedAsc  = "updated_asc"
	SortCreatedDesc = "created_at"
	SortTitle       = "title"
)

// PageKey is the position after the last row of a page.
type PageKey struct {
	ID    uuid.UUID `json:"i"`
	Time  time.Time `json:"t,omitzero"`
	Title string    `json:"s,omitempty"`
}

// KeyOf returns the page key of an item for the given sort.
func KeyOf(it ListItem, sort string) PageKey {
	k := PageKey{ID: it.ID}
	switch sort {
	case SortTitle:
		k.Title = it.Title
	case SortCreatedDesc:
		k.Time = it.CreatedAt
	default:
		k.Time = it.UpdatedAt
	}
	return k
}

// NodeFilter selects nodes for ListNodes and CountNodes.
type NodeFilter struct {
	Kinds    []domain.Kind
	Statuses []domain.Status
	// ProjectID limits the list to one project (with its components);
	// WithGlobal adds nodes without a project.
	ProjectID     *uuid.UUID
	WithGlobal    bool
	UpdatedBefore *time.Time
	UpdatedAfter  *time.Time
	Sort          string
	After         *PageKey
	Limit         int
}

func (f NodeFilter) strings() ([]string, []string) {
	ks := make([]string, len(f.Kinds))
	for i, k := range f.Kinds {
		ks[i] = string(k)
	}
	ss := make([]string, len(f.Statuses))
	for i, s := range f.Statuses {
		ss[i] = string(s)
	}
	return ks, ss
}

// ListNodes returns one page of nodes (without body) matching f.
func (s *Store) ListNodes(ctx context.Context, f NodeFilter) ([]ListItem, error) {
	ks, ss := f.strings()
	if f.Sort == "" {
		f.Sort = SortUpdatedDesc
	}
	p := dbq.ListNodePageParams{
		Kinds: ks, Statuses: ss, ProjectID: f.ProjectID, WithGlobal: f.WithGlobal,
		UpdatedBefore: f.UpdatedBefore, UpdatedAfter: f.UpdatedAfter, Sort: f.Sort, Lim: int32(f.Limit),
	}
	if f.After != nil {
		id, t, title := f.After.ID, f.After.Time, f.After.Title
		p.AfterID, p.AfterTime, p.AfterTitle = &id, &t, &title
	}
	rows, err := s.q.ListNodePage(ctx, p)
	if err != nil {
		return nil, mapErr("list nodes", err)
	}
	return rows, nil
}

// CountNodes counts the nodes matching f (cursor and limit are ignored).
func (s *Store) CountNodes(ctx context.Context, f NodeFilter) (int, error) {
	ks, ss := f.strings()
	n, err := s.q.CountNodePage(ctx, dbq.CountNodePageParams{
		Kinds: ks, Statuses: ss, ProjectID: f.ProjectID, WithGlobal: f.WithGlobal,
		UpdatedBefore: f.UpdatedBefore, UpdatedAfter: f.UpdatedAfter,
	})
	if err != nil {
		return 0, mapErr("count nodes", err)
	}
	return int(n), nil
}

// CountByProject returns node counts per project, kind and status.
func (s *Store) CountByProject(ctx context.Context) ([]ProjectCount, error) {
	rows, err := s.q.CountNodesByProject(ctx)
	return rows, mapErr("count by project", err)
}

// NodeCounts returns node counts per kind and status.
func (s *Store) NodeCounts(ctx context.Context) (map[domain.Kind]map[domain.Status]int, error) {
	rows, err := s.q.CountNodesByStatus(ctx)
	if err != nil {
		return nil, mapErr("count nodes", err)
	}
	out := map[domain.Kind]map[domain.Status]int{}
	for _, r := range rows {
		k := domain.Kind(r.Kind)
		if out[k] == nil {
			out[k] = map[domain.Status]int{}
		}
		out[k][domain.Status(r.Status)] = int(r.N)
	}
	return out, nil
}

// EdgeCounts returns the number of stored edges per type.
func (s *Store) EdgeCounts(ctx context.Context) (map[domain.EdgeType]int, error) {
	rows, err := s.q.CountEdgesByType(ctx)
	if err != nil {
		return nil, mapErr("count edges", err)
	}
	out := make(map[domain.EdgeType]int, len(rows))
	for _, r := range rows {
		out[domain.EdgeType(r.Type)] = int(r.N)
	}
	return out, nil
}

// OldestPendingEmbedding returns when the oldest node waiting for an
// embedding was created, or nil when nothing is pending.
func (s *Store) OldestPendingEmbedding(ctx context.Context) (*time.Time, error) {
	t, err := s.q.OldestPendingEmbedding(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr("oldest pending embedding", err)
	}
	return &t, nil
}

// JobStats summarises the job queue per type; done counts jobs finished
// since `since`.
func (s *Store) JobStats(ctx context.Context, since time.Time) ([]JobStat, error) {
	rows, err := s.q.JobStats(ctx, since)
	return rows, mapErr("job stats", err)
}

// SyncStates returns sync_state rows whose source starts with prefix.
func (s *Store) SyncStates(ctx context.Context, prefix string) ([]SyncState, error) {
	rows, err := s.q.ListSyncState(ctx, prefix)
	return rows, mapErr("sync state", err)
}

// SourceUpdates returns the uri and last change of every source node.
func (s *Store) SourceUpdates(ctx context.Context) ([]SourceUpdate, error) {
	rows, err := s.q.SourceUpdates(ctx)
	return rows, mapErr("source updates", err)
}

// EdgesOfType returns every stored edge of one type.
func (s *Store) EdgesOfType(ctx context.Context, t domain.EdgeType) ([]domain.Edge, error) {
	rows, err := s.q.ListEdgesOfType(ctx, string(t))
	if err != nil {
		return nil, mapErr("list edges", err)
	}
	return toEdges(rows), nil
}

// EdgesTouching returns stored edges with either end in ids (types empty = all).
func (s *Store) EdgesTouching(ctx context.Context, ids []uuid.UUID, types []domain.EdgeType) ([]domain.Edge, error) {
	ts := make([]string, 0, len(types))
	for _, t := range types {
		if t != domain.EdgeBelongsTo {
			ts = append(ts, string(t))
		}
	}
	rows, err := s.q.EdgesTouching(ctx, dbq.EdgesTouchingParams{Ids: ids, Types: ts})
	if err != nil {
		return nil, mapErr("edges touching", err)
	}
	return toEdges(rows), nil
}

func toEdges(rows []dbq.Edge) []domain.Edge {
	out := make([]domain.Edge, len(rows))
	for i, r := range rows {
		out[i] = toEdge(r)
	}
	return out
}

// GraphRows returns compact rows of the given nodes (missing ids skipped).
func (s *Store) GraphRows(ctx context.Context, ids []uuid.UUID) ([]GraphRow, error) {
	rows, err := s.q.GraphNodes(ctx, ids)
	return rows, mapErr("graph nodes", err)
}

// ChildRows returns nodes whose belongs_to edge points at one of ids,
// filtered by kinds and statuses, newest first, at most limit.
func (s *Store) ChildRows(ctx context.Context, ids []uuid.UUID, kinds []domain.Kind, statuses []domain.Status, limit int) ([]GraphRow, error) {
	ks, ss := NodeFilter{Kinds: kinds, Statuses: statuses}.strings()
	rows, err := s.q.ChildNodes(ctx, dbq.ChildNodesParams{Ids: ids, Kinds: ks, Statuses: ss, Lim: int32(limit)})
	if err != nil {
		return nil, mapErr("child nodes", err)
	}
	out := make([]GraphRow, len(rows))
	for i, r := range rows {
		out[i] = GraphRow(r)
	}
	return out, nil
}

// Degrees returns the number of edges (stored and virtual) of each node.
func (s *Store) Degrees(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := s.q.NodeDegrees(ctx, ids)
	if err != nil {
		return nil, mapErr("node degrees", err)
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, r := range rows {
		out[r.ID] = int(r.Degree)
	}
	return out, nil
}

// CommitRange selects commits by committed_at in [From, To).
type CommitRange struct {
	From, To   time.Time
	WithMerges bool
}

// CommitCounts returns the number of commits per project in the range.
func (s *Store) CommitCounts(ctx context.Context, r CommitRange) ([]CommitCount, error) {
	rows, err := s.q.TimelineCommitCounts(ctx, dbq.TimelineCommitCountsParams{FromAt: r.From, ToAt: r.To, WithMerges: r.WithMerges})
	return rows, mapErr("commit counts", err)
}

// CommitBuckets counts commits of the projects per date_trunc unit.
func (s *Store) CommitBuckets(ctx context.Context, r CommitRange, unit string, projectIDs []uuid.UUID) ([]CommitBucket, error) {
	rows, err := s.q.TimelineCommitBuckets(ctx, dbq.TimelineCommitBucketsParams{
		Unit: unit, ProjectIds: projectIDs, FromAt: r.From, ToAt: r.To, WithMerges: r.WithMerges,
	})
	return rows, mapErr("commit buckets", err)
}

// TimelineCommits returns commits of the projects (and global ones when
// withGlobal) in the range, newest first, at most limit.
func (s *Store) TimelineCommits(ctx context.Context, r CommitRange, projectIDs []uuid.UUID, withGlobal bool, limit int) ([]TimelineCommit, error) {
	rows, err := s.q.TimelineCommits(ctx, dbq.TimelineCommitsParams{
		ProjectIds: projectIDs, WithGlobal: withGlobal, FromAt: r.From, ToAt: r.To, WithMerges: r.WithMerges, Lim: int32(limit),
	})
	return rows, mapErr("timeline commits", err)
}

// RecentCommits returns non-merge commits of a project (all projects when
// projectID is nil) committed at or after since, newest first, at most limit.
func (s *Store) RecentCommits(ctx context.Context, projectID *uuid.UUID, since time.Time, limit int) ([]RecentCommit, error) {
	rows, err := s.q.RecentCommits(ctx, dbq.RecentCommitsParams{ProjectID: projectID, Since: since, Lim: int32(limit)})
	return rows, mapErr("recent commits", err)
}

// AffectsEdges returns every affects edge with facts about both ends.
func (s *Store) AffectsEdges(ctx context.Context) ([]AffectsEdge, error) {
	rows, err := s.q.AffectsEdges(ctx)
	return rows, mapErr("affects edges", err)
}

// DraftDuplicates returns up to 5 active nodes of the draft's kind and
// project with cosine ≥ minCosine or title trigram similarity ≥ minTrigram.
func (s *Store) DraftDuplicates(ctx context.Context, draftID uuid.UUID, minCosine, minTrigram float32) ([]DraftDuplicate, error) {
	rows, err := s.q.DraftDuplicates(ctx, dbq.DraftDuplicatesParams{DraftID: draftID, MinCosine: minCosine, MinTrigram: minTrigram})
	return rows, mapErr("draft duplicates", err)
}

// VersionConflictError reports that a node changed since the caller read it.
type VersionConflictError struct {
	ID       uuid.UUID
	Expected int
	Current  int
}

func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("node %s is at version %d, not %d: it was changed meanwhile; reload and retry", e.ID, e.Current, e.Expected)
}

// Is makes errors.Is(err, ErrConflict) true for version conflicts.
func (e *VersionConflictError) Is(target error) bool { return target == ErrConflict }

// CheckVersion returns a *VersionConflictError when expected is set (> 0)
// and differs from the node's current version. Mutators call it under the
// row lock, which makes the check atomic with the update.
func CheckVersion(n domain.Node, expected int) error {
	if expected > 0 && n.Version != expected {
		return &VersionConflictError{ID: n.ID, Expected: expected, Current: n.Version}
	}
	return nil
}
