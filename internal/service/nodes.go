package service

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// ListInput filters GET /api/v1/nodes (docs/api.md).
type ListInput struct {
	Kinds         []string
	Project       string
	ProjectOnly   bool
	Statuses      []string
	UpdatedBefore *time.Time
	UpdatedAfter  *time.Time
	StaleDays     int
	Sort          string
	Limit         int
	Cursor        string
}

// ListItem is a node without body and attrs.
type ListItem struct {
	ID          uuid.UUID     `json:"id"`
	Kind        domain.Kind   `json:"kind"`
	Title       string        `json:"title"`
	Summary     string        `json:"summary,omitempty"`
	Status      domain.Status `json:"status"`
	Project     *string       `json:"project"`
	ProjectID   *uuid.UUID    `json:"project_id"`
	ComponentID *uuid.UUID    `json:"component_id"`
	Tags        []string      `json:"tags"`
	Version     int           `json:"version"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

type listCursor struct {
	Sort string        `json:"o"`
	Key  store.PageKey `json:"k"`
}

// ListNodes returns one page of nodes matching in.
func (s *Service) ListNodes(ctx context.Context, in ListInput) (Page[ListItem], error) {
	f := store.NodeFilter{Limit: pageSize(in.Limit)}
	var err error
	if len(in.Kinds) == 0 {
		f.Kinds = defaultKinds()
	} else if f.Kinds, err = parseKinds(in.Kinds); err != nil {
		return Page[ListItem]{}, err
	}
	if len(in.Statuses) == 0 {
		f.Statuses = []domain.Status{domain.StatusActive}
	} else if f.Statuses, err = parseStatuses(in.Statuses, allStatuses...); err != nil {
		return Page[ListItem]{}, err
	}
	if in.Project != "" {
		sc, err := s.ResolveScope(ctx, in.Project)
		if err != nil {
			return Page[ListItem]{}, err
		}
		if sc.Project == nil {
			// A path outside every project sees global knowledge only.
			nobody := uuid.Nil
			f.ProjectID, f.WithGlobal = &nobody, true
		} else {
			f.ProjectID, f.WithGlobal = sc.ProjectID(), !in.ProjectOnly
		}
	}
	f.UpdatedBefore, f.UpdatedAfter = in.UpdatedBefore, in.UpdatedAfter
	if in.StaleDays > 0 {
		t := s.now().Add(-time.Duration(in.StaleDays) * 24 * time.Hour)
		if f.UpdatedBefore == nil || t.Before(*f.UpdatedBefore) {
			f.UpdatedBefore = &t
		}
	}
	switch in.Sort {
	case "", "updated_at":
		f.Sort = store.SortUpdatedDesc
	case "created_at":
		f.Sort = store.SortCreatedDesc
	case "title":
		f.Sort = store.SortTitle
	case "updated_asc":
		f.Sort = store.SortUpdatedAsc
	default:
		return Page[ListItem]{}, tagField(invalid("sort %q is invalid; one of: updated_at, created_at, title", in.Sort), "sort")
	}
	if in.Cursor != "" {
		var c listCursor
		if err := decodeCursor(in.Cursor, &c); err != nil {
			return Page[ListItem]{}, err
		}
		if c.Sort != f.Sort {
			return Page[ListItem]{}, invalid("cursor belongs to sort %q, not %q", c.Sort, f.Sort)
		}
		f.After = &c.Key
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return Page[ListItem]{}, err
	}
	total, err := s.st.CountNodes(ctx, f)
	if err != nil {
		return Page[ListItem]{}, err
	}
	limit := f.Limit
	f.Limit = limit + 1
	rows, err := s.st.ListNodes(ctx, f)
	if err != nil {
		return Page[ListItem]{}, err
	}
	out := Page[ListItem]{Items: make([]ListItem, 0, min(len(rows), limit)), Total: total}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = encodeCursor(listCursor{Sort: f.Sort, Key: store.KeyOf(rows[limit-1], f.Sort)})
	}
	for _, r := range rows {
		out.Items = append(out.Items, listItem(r, cat))
	}
	return out, nil
}

func listItem(r store.ListItem, cat *catalog) ListItem {
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	return ListItem{
		ID: r.ID, Kind: domain.Kind(r.Kind), Title: r.Title, Summary: r.Summary, Status: domain.Status(r.Status),
		Project: cat.slugOf(r.ProjectID), ProjectID: r.ProjectID, ComponentID: r.ComponentID, Tags: tags,
		Version: int(r.Version), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// HistoryItem is one version in the history list.
type HistoryItem struct {
	Version       int             `json:"version"`
	Reason        string          `json:"reason"`
	ChangedBy     string          `json:"changed_by"`
	CreatedAt     time.Time       `json:"created_at"`
	ChangedFields []string        `json:"changed_fields"`
	Snapshot      json.RawMessage `json:"snapshot,omitempty"`
}

// HistoryPage returns the versions of a node, newest first.
func (s *Service) HistoryPage(ctx context.Context, id uuid.UUID, limit int, cursor string, withSnapshots bool) (Page[HistoryItem], error) {
	if _, err := s.st.GetNode(ctx, id); err != nil {
		return Page[HistoryItem]{}, wrapStoreErr(err)
	}
	versions, err := s.st.History(ctx, id)
	if err != nil {
		return Page[HistoryItem]{}, err
	}
	before := int(^uint(0) >> 1)
	if cursor != "" {
		if err := decodeCursor(cursor, &before); err != nil {
			return Page[HistoryItem]{}, err
		}
	}
	limit = pageSize(limit)
	out := Page[HistoryItem]{Items: []HistoryItem{}, Total: len(versions)}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.Version >= before {
			continue
		}
		if len(out.Items) == limit {
			out.NextCursor = encodeCursor(out.Items[limit-1].Version)
			break
		}
		it := HistoryItem{Version: v.Version, Reason: v.Reason, ChangedBy: v.ChangedBy, CreatedAt: v.CreatedAt, ChangedFields: []string{}}
		if i > 0 {
			it.ChangedFields = changedFields(versions[i-1].Snapshot, v.Snapshot)
		}
		if withSnapshots {
			it.Snapshot = v.Snapshot
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// Snapshot fields that change on every write and say nothing to a reader.
var ignoredSnapshotFields = map[string]bool{"updated_at": true, "version": true, "embedding_status": true}

func decodeSnapshot(raw json.RawMessage) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

// changedFields lists the top-level fields (and attrs.<key>) that differ
// between two snapshots, in a stable order.
func changedFields(prev, next json.RawMessage) []string {
	a, b := decodeSnapshot(prev), decodeSnapshot(next)
	var out []string
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	for k := range keys {
		if ignoredSnapshotFields[k] {
			continue
		}
		if k == "attrs" {
			for _, ak := range attrChanges(a["attrs"], b["attrs"]) {
				out = append(out, "attrs."+ak.Key)
			}
			continue
		}
		if !reflect.DeepEqual(a[k], b[k]) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// FieldChange is one changed top-level field in a diff.
type FieldChange struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// AttrChange is one changed attribute in a diff.
type AttrChange struct {
	Key    string `json:"key"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// Diff is the difference between two versions of a node.
type Diff struct {
	ID       uuid.UUID     `json:"id"`
	From     int           `json:"from"`
	To       int           `json:"to"`
	Fields   []FieldChange `json:"fields"`
	Attrs    []AttrChange  `json:"attrs"`
	BodyDiff string        `json:"body_diff"`
}

// Top-level fields compared by Diff, in output order.
var diffFields = []string{"title", "summary", "status", "tags", "project_id", "component_id", "valid_to", "confidence"}

// DiffVersions compares two versions of a node; zero from/to pick the
// defaults (previous and current version).
func (s *Service) DiffVersions(ctx context.Context, id uuid.UUID, from, to int) (Diff, error) {
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		return Diff{}, wrapStoreErr(err)
	}
	versions, err := s.st.History(ctx, id)
	if err != nil {
		return Diff{}, err
	}
	if to == 0 {
		to = n.Version
	}
	if from == 0 {
		from = to - 1
	}
	byVersion := map[int]json.RawMessage{}
	for _, v := range versions {
		byVersion[v.Version] = v.Snapshot
	}
	if from >= to || byVersion[from] == nil || byVersion[to] == nil {
		return Diff{}, invalid("cannot diff versions %d..%d of %s: need from < to, both between 1 and %d", from, to, id, n.Version)
	}
	a, b := decodeSnapshot(byVersion[from]), decodeSnapshot(byVersion[to])
	d := Diff{ID: id, From: from, To: to, Fields: []FieldChange{}, Attrs: attrChanges(a["attrs"], b["attrs"])}
	for _, f := range diffFields {
		if !reflect.DeepEqual(a[f], b[f]) {
			d.Fields = append(d.Fields, FieldChange{Field: f, Before: a[f], After: b[f]})
		}
	}
	before, _ := a["body"].(string)
	after, _ := b["body"].(string)
	if before != after {
		d.BodyDiff = UnifiedDiff(before, after, "v"+itoa(from), "v"+itoa(to))
	}
	return d, nil
}

func attrChanges(prev, next any) []AttrChange {
	a, _ := prev.(map[string]any)
	b, _ := next.(map[string]any)
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.Sort(sorted)
	out := []AttrChange{}
	for _, k := range sorted {
		if !reflect.DeepEqual(a[k], b[k]) {
			out = append(out, AttrChange{Key: k, Before: a[k], After: b[k]})
		}
	}
	return out
}

// UpdateOut is the result of update and archive.
type UpdateOut struct {
	ID      uuid.UUID     `json:"id"`
	Version int           `json:"version"`
	Status  domain.Status `json:"status"`
}

// Archive moves a node to archived; it is the UI's only deletion.
func (s *Service) Archive(ctx context.Context, id uuid.UUID, reason string, expected int, by Actor) (UpdateOut, error) {
	st := string(domain.StatusArchived)
	n, err := s.UpdateVersion(ctx, id, Patch{Status: &st}, reason, expected, by)
	if err != nil {
		return UpdateOut{}, err
	}
	return UpdateOut{ID: n.ID, Version: n.Version, Status: n.Status}, nil
}

// Meta lists enums and limits for the UI.
type Meta struct {
	Version       string            `json:"version"`
	Kinds         []domain.Kind     `json:"kinds"`
	WritableKinds []domain.Kind     `json:"writable_kinds"`
	Statuses      []domain.Status   `json:"statuses"`
	EdgeTypes     []domain.EdgeType `json:"edge_types"`
	Categories    []domain.Category `json:"categories"`
	PlanStatuses  []string          `json:"plan_statuses"`
	ChangeTypes   []string          `json:"change_types"`
	NoteTypes     []string          `json:"note_types"`
	// Commitment enums (ADR-0006).
	Directions         []string       `json:"directions"`
	CommitmentStatuses []string       `json:"commitment_statuses"`
	Origins            []string       `json:"origins"`
	CommitmentGroups   []string       `json:"commitment_groups"`
	Limits             map[string]int `json:"limits"`
}

// MetaInfo returns the enums of internal/domain.
func MetaInfo(version string) Meta {
	return Meta{
		Version: version, Kinds: domain.Kinds, WritableKinds: domain.WritableKinds(), Statuses: allStatuses,
		EdgeTypes: domain.EdgeTypes, Categories: domain.Categories,
		PlanStatuses: domain.PlanStatuses(), ChangeTypes: domain.ChangeTypes(), NoteTypes: domain.NoteTypes(),
		Directions: domain.Directions(), CommitmentStatuses: domain.CommitmentStatuses(), Origins: domain.Origins(),
		CommitmentGroups: CommitmentGroups(),
		Limits: map[string]int{
			"graph_max_nodes": MaxGraphNodes, "graph_max_depth": MaxGraphDepth,
			"search_max_limit": MaxSearchLimit, "context_default_max_tokens": DefaultContextTokens,
		},
	}
}

// UnifiedDiff returns a unified diff (3 lines of context) of two texts.
func UnifiedDiff(a, b, nameA, nameB string) string {
	x, y := splitLines(a), splitLines(b)
	ops := diffLines(x, y)
	const ctxLines = 3
	var sb strings.Builder
	sb.WriteString("--- " + nameA + "\n+++ " + nameB + "\n")
	// Walk ops and group changes into hunks with context.
	i := 0
	for i < len(ops) {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(i-ctxLines, 0)
		end := i
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			// Count the run of equal lines; a long run closes the hunk.
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*ctxLines {
				end = min(end+ctxLines, len(ops))
				break
			}
			end = run
		}
		aStart, bStart, aLen, bLen := 0, 0, 0, 0
		for _, op := range ops[:start] {
			if op.kind != '+' {
				aStart++
			}
			if op.kind != '-' {
				bStart++
			}
		}
		for _, op := range ops[start:end] {
			if op.kind != '+' {
				aLen++
			}
			if op.kind != '-' {
				bLen++
			}
		}
		sb.WriteString("@@ -" + hunkRange(aStart, aLen) + " +" + hunkRange(bStart, bLen) + " @@\n")
		for _, op := range ops[start:end] {
			sb.WriteByte(op.kind)
			sb.WriteString(op.line)
			sb.WriteByte('\n')
		}
		i = end
	}
	return sb.String()
}

func hunkRange(start, n int) string {
	if n == 0 {
		return itoa(start) + ",0"
	}
	if n == 1 {
		return itoa(start + 1)
	}
	return itoa(start+1) + "," + itoa(n)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
}

// diffLines is an LCS line diff. Bodies are small (markdown notes), so the
// quadratic table is fine; very long inputs fall back to replace-all.
func diffLines(a, b []string) []diffOp {
	if len(a)*len(b) > 4_000_000 {
		ops := make([]diffOp, 0, len(a)+len(b))
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	n, m := len(a), len(b)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{'+', b[j]})
	}
	return ops
}
