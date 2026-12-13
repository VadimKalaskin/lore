package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// Sentinel errors callers can match with errors.Is.
var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrNotActive = errors.New("node is not active")
)

// Store wraps the connection pool and generated queries. All multi-statement
// writes run in a transaction and append a node_versions row.
type Store struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

// New creates a Store over an open pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: dbq.New(pool)}
}

// Pool exposes the pool for health checks and migrations.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Q exposes read-only generated queries to sibling packages (search).
func (s *Store) Q() *dbq.Queries { return s.q }

func (s *Store) tx(ctx context.Context, fn func(q *dbq.Queries) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(s.q.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// NewNode is the input of CreateNode. Attrs must already be normalized by
// domain.NormalizeAttrs.
type NewNode struct {
	Kind  domain.Kind
	Title string
	// Summary is derived (domain.DeriveSummary) when empty.
	Summary     string
	Body        string
	Status      domain.Status
	ProjectID   *uuid.UUID
	ComponentID *uuid.UUID
	Tags        []string
	Attrs       json.RawMessage
	Confidence  *float32
	Evidence    string
	UpdateOf    *uuid.UUID
	CreatedBy   string
	Links       []domain.Link
	// Reason is recorded in the first node_versions row.
	Reason string
}

// CreateNode inserts a node with its links and version 1.
func (s *Store) CreateNode(ctx context.Context, n NewNode) (domain.Node, error) {
	var id uuid.UUID
	err := s.tx(ctx, func(q *dbq.Queries) error {
		var err error
		id, err = createNode(ctx, q, n)
		return err
	})
	if err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, id)
}

func createNode(ctx context.Context, q *dbq.Queries, n NewNode) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("new id: %w", err)
	}
	if n.Status == "" {
		n.Status = domain.StatusActive
	}
	if n.Tags == nil {
		n.Tags = []string{}
	}
	if n.Attrs == nil {
		n.Attrs = json.RawMessage("{}")
	}
	if n.Reason == "" {
		n.Reason = "create"
	}
	n.Summary = summaryFor(n.Kind, n.Summary, n.Title, n.Body, n.Attrs)
	err = q.InsertNode(ctx, dbq.InsertNodeParams{
		ID: id, Kind: string(n.Kind), Title: n.Title, Body: n.Body, Status: string(n.Status),
		ProjectID: n.ProjectID, ComponentID: n.ComponentID, Tags: n.Tags, Attrs: n.Attrs,
		Confidence: n.Confidence, Evidence: n.Evidence, UpdateOf: n.UpdateOf, CreatedBy: n.CreatedBy,
		Summary: n.Summary,
	})
	if err != nil {
		return uuid.Nil, mapErr("insert node", err)
	}
	if err := q.InsertNodeVersion(ctx, dbq.InsertNodeVersionParams{NodeID: id, Reason: n.Reason, ChangedBy: n.CreatedBy}); err != nil {
		return uuid.Nil, mapErr("insert version", err)
	}
	if err := link(ctx, q, id, n.Kind, n.Links, n.CreatedBy); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// link validates and stores outgoing edges of a node.
func link(ctx context.Context, q *dbq.Queries, from uuid.UUID, fromKind domain.Kind, links []domain.Link, by string) error {
	for _, l := range links {
		target, err := q.GetNode(ctx, l.ToID)
		if err != nil {
			return mapErr(fmt.Sprintf("link %s target %s", l.Type, l.ToID), err)
		}
		if err := domain.ValidateLink(l.Type, fromKind, domain.Kind(target.Kind)); err != nil {
			return fmt.Errorf("link to %s: %w", l.ToID, err)
		}
		if err := insertEdge(ctx, q, l.Type, from, l.ToID, by); err != nil {
			return err
		}
	}
	return nil
}

func insertEdge(ctx context.Context, q *dbq.Queries, t domain.EdgeType, from, to uuid.UUID, by string) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("new id: %w", err)
	}
	err = q.InsertEdge(ctx, dbq.InsertEdgeParams{
		ID: id, Type: string(t), FromID: from, ToID: to, Attrs: json.RawMessage("{}"), CreatedBy: by,
	})
	return mapErr("insert edge", err)
}

// AddLinks stores extra outgoing edges of an existing node.
func (s *Store) AddLinks(ctx context.Context, from uuid.UUID, links []domain.Link, by string) error {
	return s.tx(ctx, func(q *dbq.Queries) error {
		n, err := q.GetNode(ctx, from)
		if err != nil {
			return mapErr("get node", err)
		}
		return link(ctx, q, from, domain.Kind(n.Kind), links, by)
	})
}

// Mutator changes a locked copy of a node. It must not change ID, Kind or
// Version. Returning an error aborts the update.
type Mutator func(cur domain.Node) (domain.Node, error)

// UpdateNode applies fn to the current node under a row lock, bumps the
// version and records the change in node_versions.
func (s *Store) UpdateNode(ctx context.Context, id uuid.UUID, fn Mutator, reason, by string) (domain.Node, error) {
	return s.UpdateNodeWithLinks(ctx, id, fn, reason, by, nil)
}

// UpdateNodeWithLinks commits the new version and additional edges together.
func (s *Store) UpdateNodeWithLinks(ctx context.Context, id uuid.UUID, fn Mutator, reason, by string, links []domain.Link) (domain.Node, error) {
	err := s.tx(ctx, func(q *dbq.Queries) error {
		if err := updateNode(ctx, q, id, fn, reason, by); err != nil || len(links) == 0 {
			return err
		}
		row, err := q.GetNode(ctx, id)
		if err != nil {
			return mapErr("get node", err)
		}
		return link(ctx, q, id, domain.Kind(row.Kind), links, by)
	})
	if err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, id)
}

func updateNode(ctx context.Context, q *dbq.Queries, id uuid.UUID, fn Mutator, reason, by string) error {
	if _, err := q.LockNode(ctx, id); err != nil {
		return mapErr("lock node", err)
	}
	row, err := q.GetNode(ctx, id)
	if err != nil {
		return mapErr("get node", err)
	}
	cur := toNode(row)
	next, err := fn(cur)
	if err != nil {
		return err
	}
	if next.Tags == nil {
		next.Tags = []string{}
	}
	// An auto-derived summary follows the new body/attrs; an authored one
	// stays unless the mutator changed it (ADR-0003).
	if next.Summary == cur.Summary && cur.Summary == domain.DeriveSummary(cur.Kind, cur.Title, cur.Body, cur.Attrs) {
		next.Summary = ""
	}
	next.Summary = summaryFor(next.Kind, next.Summary, next.Title, next.Body, next.Attrs)
	err = q.UpdateNode(ctx, dbq.UpdateNodeParams{
		ID: id, Title: next.Title, Summary: next.Summary, Body: next.Body, Status: string(next.Status), Tags: next.Tags,
		Attrs: next.Attrs, ValidTo: next.ValidTo, ProjectID: next.ProjectID, ComponentID: next.ComponentID,
		// The embedding text includes key attrs (rule, decision, …).
		Reembed: next.Title != cur.Title || next.Body != cur.Body || !bytes.Equal(next.Attrs, cur.Attrs),
	})
	if err != nil {
		return mapErr("update node", err)
	}
	if err := q.InsertNodeVersion(ctx, dbq.InsertNodeVersionParams{NodeID: id, Reason: reason, ChangedBy: by}); err != nil {
		return mapErr("insert version", err)
	}
	return nil
}

// summaryFor returns the stored summary: a convention's rule or a
// commitment's "counterparty — title — due", else the given one, else the
// derived one, clipped to domain.MaxSummaryRunes.
func summaryFor(kind domain.Kind, given, title, body string, attrs json.RawMessage) string {
	if kind == domain.KindConvention || kind == domain.KindCommitment {
		if d := domain.DeriveSummary(kind, title, body, attrs); d != "" {
			return d
		}
	}
	if strings.TrimSpace(given) != "" {
		return domain.Clip(given, domain.MaxSummaryRunes)
	}
	return domain.DeriveSummary(kind, title, body, attrs)
}

// BackfillSummaries fills empty summaries of existing nodes (after
// migration 00003). It is idempotent and creates no versions.
func (s *Store) BackfillSummaries(ctx context.Context) (int, error) {
	rows, err := s.q.ListMissingSummaries(ctx)
	if err != nil {
		return 0, mapErr("list missing summaries", err)
	}
	n := 0
	for _, r := range rows {
		sum := domain.DeriveSummary(domain.Kind(r.Kind), "", r.Body, r.Attrs)
		if sum == "" {
			continue
		}
		if err := s.q.SetSummary(ctx, dbq.SetSummaryParams{ID: r.ID, Summary: sum}); err != nil {
			return n, mapErr("set summary", err)
		}
		n++
	}
	return n, nil
}

// Supersede atomically creates the replacement node, links it with
// supersedes → old, and marks the old node superseded with valid_to = now.
func (s *Store) Supersede(ctx context.Context, oldID uuid.UUID, n NewNode, reason string) (domain.Node, error) {
	return s.SupersedeVersion(ctx, oldID, 0, n, reason)
}

// SupersedeVersion is Supersede that first checks, under the row lock, that
// the old node is still at version expected (0 = no check).
func (s *Store) SupersedeVersion(ctx context.Context, oldID uuid.UUID, expected int, n NewNode, reason string) (domain.Node, error) {
	var newID uuid.UUID
	err := s.tx(ctx, func(q *dbq.Queries) error {
		lock, err := q.LockNode(ctx, oldID)
		if err != nil {
			return mapErr("lock old node", err)
		}
		if domain.Status(lock.Status) != domain.StatusActive {
			return fmt.Errorf("supersede %s (status %s): %w", oldID, lock.Status, ErrNotActive)
		}
		if expected > 0 && int(lock.Version) != expected {
			return &VersionConflictError{ID: oldID, Expected: expected, Current: int(lock.Version)}
		}
		if domain.Kind(lock.Kind) != n.Kind {
			return fmt.Errorf("supersede %s: new kind %s differs from old kind %s", oldID, n.Kind, lock.Kind)
		}
		n.Status = domain.StatusActive
		if n.Reason == "" {
			n.Reason = "supersedes " + oldID.String() + ": " + reason
		}
		newID, err = createNode(ctx, q, n)
		if err != nil {
			return err
		}
		if err := insertEdge(ctx, q, domain.EdgeSupersedes, newID, oldID, n.CreatedBy); err != nil {
			return err
		}
		now := time.Now()
		return updateNode(ctx, q, oldID, func(cur domain.Node) (domain.Node, error) {
			cur.Status = domain.StatusSuperseded
			cur.ValidTo = &now
			return cur, nil
		}, "superseded by "+newID.String()+": "+reason, n.CreatedBy)
	})
	if err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, newID)
}

// GetNode returns a node by id.
func (s *Store) GetNode(ctx context.Context, id uuid.UUID) (domain.Node, error) {
	row, err := s.q.GetNode(ctx, id)
	if err != nil {
		return domain.Node{}, mapErr("get node "+id.String(), err)
	}
	return toNode(row), nil
}

// GetNodes returns nodes by ids in unspecified order; missing ids are skipped.
func (s *Store) GetNodes(ctx context.Context, ids []uuid.UUID) ([]domain.Node, error) {
	rows, err := s.q.GetNodesByIDs(ctx, ids)
	if err != nil {
		return nil, mapErr("get nodes", err)
	}
	return toNodes(rows), nil
}

// Edges returns stored edges touching id plus its virtual belongs_to edge.
func (s *Store) Edges(ctx context.Context, n domain.Node) ([]domain.Edge, error) {
	rows, err := s.q.ListEdgesOf(ctx, n.ID)
	if err != nil {
		return nil, mapErr("list edges", err)
	}
	out := make([]domain.Edge, 0, len(rows)+1)
	if e, ok := belongsTo(n); ok {
		out = append(out, e)
	}
	for _, r := range rows {
		out = append(out, toEdge(r))
	}
	return out, nil
}

// History returns all versions of a node, oldest first.
func (s *Store) History(ctx context.Context, id uuid.UUID) ([]domain.Version, error) {
	rows, err := s.q.ListNodeVersions(ctx, id)
	if err != nil {
		return nil, mapErr("list versions", err)
	}
	out := make([]domain.Version, len(rows))
	for i, r := range rows {
		out[i] = domain.Version{Version: int(r.Version), Snapshot: r.Snapshot, Reason: r.Reason, ChangedBy: r.ChangedBy, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// Subgraph is a set of nodes and the edges among them.
type Subgraph struct {
	Nodes []domain.Node `json:"nodes"`
	Edges []domain.Edge `json:"edges"`
}

// Neighbors walks up to depth hops from root over the given edge types
// (empty = all, including virtual belongs_to) and returns at most limit nodes.
func (s *Store) Neighbors(ctx context.Context, root uuid.UUID, types []domain.EdgeType, depth, limit int) (Subgraph, error) {
	if _, err := s.GetNode(ctx, root); err != nil {
		return Subgraph{}, err
	}
	stored := []string{}
	withBelongs := len(types) == 0
	for _, t := range types {
		if t == domain.EdgeBelongsTo {
			withBelongs = true
			continue
		}
		stored = append(stored, string(t))
	}
	// Only belongs_to requested: walk no stored edges at all.
	onlyBelongs := len(types) > 0 && len(stored) == 0
	walkTypes := stored
	if onlyBelongs {
		walkTypes = []string{"__none__"}
	}
	rows, err := s.q.Walk(ctx, dbq.WalkParams{
		Root: root, Types: walkTypes, WithBelongsTo: withBelongs, MaxDepth: int32(depth), Lim: int32(limit),
	})
	if err != nil {
		return Subgraph{}, mapErr("walk", err)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	nodes, err := s.GetNodes(ctx, ids)
	if err != nil {
		return Subgraph{}, err
	}
	order := make(map[uuid.UUID]int, len(ids))
	for i, id := range ids {
		order[id] = i
	}
	sortByOrder(nodes, order)

	g := Subgraph{Nodes: nodes, Edges: []domain.Edge{}}
	if withBelongs {
		for _, n := range nodes {
			if e, ok := belongsTo(n); ok {
				if _, in := order[e.ToID]; in {
					g.Edges = append(g.Edges, e)
				}
			}
		}
	}
	if !onlyBelongs {
		edges, err := s.q.ListEdgesAmong(ctx, dbq.ListEdgesAmongParams{Ids: ids, Types: stored})
		if err != nil {
			return Subgraph{}, mapErr("list edges", err)
		}
		for _, e := range edges {
			g.Edges = append(g.Edges, toEdge(e))
		}
	}
	return g, nil
}

// Purge hard-deletes a node with its versions and edges (for leaked secrets).
func (s *Store) Purge(ctx context.Context, id uuid.UUID) error {
	n, err := s.q.DeleteNode(ctx, id)
	if err != nil {
		return mapErr("purge", err)
	}
	if n == 0 {
		return fmt.Errorf("purge %s: %w", id, ErrNotFound)
	}
	return nil
}

func belongsTo(n domain.Node) (domain.Edge, bool) {
	var to *uuid.UUID
	switch {
	case n.ComponentID != nil:
		to = n.ComponentID
	case n.ProjectID != nil:
		to = n.ProjectID
	default:
		return domain.Edge{}, false
	}
	return domain.Edge{Type: domain.EdgeBelongsTo, FromID: n.ID, ToID: *to, CreatedAt: n.CreatedAt}, true
}

func mapErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%s: %w", op, ErrNotFound)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fmt.Errorf("%s: %w (%s)", op, ErrConflict, pg.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// Contradictions returns contradicts edges touching any of ids.
func (s *Store) Contradictions(ctx context.Context, ids []uuid.UUID) ([]domain.Edge, error) {
	rows, err := s.q.ContradictionsTouching(ctx, ids)
	if err != nil {
		return nil, mapErr("contradictions", err)
	}
	out := make([]domain.Edge, len(rows))
	for i, r := range rows {
		out[i] = toEdge(r)
	}
	return out, nil
}
