package service

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// TimelineInput is GET /api/v1/timeline (docs/api.md).
type TimelineInput struct {
	From, To        *time.Time
	Projects        []string
	Kinds           []string
	IncludeInactive bool
	IncludeMerges   bool
	Commits         string
	Limit           int
}

// Timeline limits.
const (
	DefaultTimelineRange = 90 * 24 * time.Hour
	MaxTimelineRange     = 5 * 366 * 24 * time.Hour
	DefaultTimelineLimit = 2000
	MaxTimelineLimit     = 5000
	// commitBucketThreshold is the number of commits in range above which a
	// lane gets buckets instead of commit items (commits=auto).
	commitBucketThreshold = 200
	// globalLane names the lane of nodes without a project in `projects`.
	globalLane = "global"
)

// TimelineItem is a decision, change, plan or commit on a lane. Fields that
// belong to other kinds are omitted, so it is a map.
type TimelineItem map[string]any

// Bucket is a number of commits in [start, end).
type Bucket struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Count int       `json:"count"`
}

// Lane is one project (or the global lane) on the timeline.
type Lane struct {
	Project       *string        `json:"project"`
	ProjectID     *uuid.UUID     `json:"project_id"`
	Items         []TimelineItem `json:"items"`
	CommitBuckets []Bucket       `json:"commit_buckets"`
}

// Timeline is the timeline response.
type Timeline struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Bucket    *string   `json:"bucket"`
	Lanes     []Lane    `json:"lanes"`
	Truncated bool      `json:"truncated"`
}

var timelineKinds = []domain.Kind{domain.KindDecision, domain.KindChange, domain.KindPlan, domain.KindCommit}

// laneKey is a project id or uuid.Nil for the global lane.
type laneKey = uuid.UUID

func laneOf(projectID *uuid.UUID) laneKey {
	if projectID == nil {
		return uuid.Nil
	}
	return *projectID
}

type timedItem struct {
	lane laneKey
	at   time.Time
	item TimelineItem
}

// Timeline returns decisions, changes, plans and commits per project lane.
func (s *Service) Timeline(ctx context.Context, in TimelineInput) (Timeline, error) {
	// Round "now" up to the next whole second: items created during the
	// current second must be inside the default window (the range end is
	// exclusive), and the output stays stable to the second.
	now := s.now().UTC()
	if t := now.Truncate(time.Second); !t.Equal(now) {
		now = t.Add(time.Second)
	}
	to := now
	if in.To != nil {
		to = in.To.UTC()
	}
	from := to.Add(-DefaultTimelineRange)
	if in.From != nil {
		from = in.From.UTC()
	}
	if !from.Before(to) {
		return Timeline{}, tagField(invalid("from must be before to"), "from")
	}
	if to.Sub(from) > MaxTimelineRange {
		return Timeline{}, tagField(invalid("range %s..%s is longer than 5 years", from.Format(time.DateOnly), to.Format(time.DateOnly)), "from")
	}
	limit := in.Limit
	if limit == 0 {
		limit = DefaultTimelineLimit
	}
	if limit < 1 || limit > MaxTimelineLimit {
		return Timeline{}, tagField(invalid("limit %d is out of range 1..%d", limit, MaxTimelineLimit), "limit")
	}
	kinds := timelineKinds
	if len(in.Kinds) > 0 {
		ks, err := parseKinds(in.Kinds)
		if err != nil {
			return Timeline{}, err
		}
		for _, k := range ks {
			if !slices.Contains(timelineKinds, k) {
				return Timeline{}, tagField(invalid("kind %s is not on the timeline; one of: decision, change, plan, commit", k), "kinds")
			}
		}
		kinds = ks
	}
	commits := in.Commits
	if commits == "" {
		commits = "auto"
	}
	if !slices.Contains([]string{"auto", "items", "buckets", "none"}, commits) {
		return Timeline{}, tagField(invalid("commits %q is invalid; one of: auto, items, buckets, none", commits), "commits")
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return Timeline{}, err
	}
	// Lane filter: nil = all lanes.
	var lanes map[laneKey]bool
	if len(in.Projects) > 0 {
		lanes = map[laneKey]bool{}
		for _, p := range in.Projects {
			if p == globalLane {
				lanes[uuid.Nil] = true
				continue
			}
			id, ok := cat.bySlug[p]
			if !ok {
				return Timeline{}, tagField(s.unknownSlug(ctx, p), "projects")
			}
			lanes[id] = true
		}
	}
	inLane := func(k laneKey) bool { return lanes == nil || lanes[k] }

	var items []timedItem
	var nodeKinds []domain.Kind
	for _, k := range kinds {
		if k != domain.KindCommit {
			nodeKinds = append(nodeKinds, k)
		}
	}
	if len(nodeKinds) > 0 {
		statuses := []domain.Status{domain.StatusActive}
		if in.IncludeInactive {
			statuses = append(statuses, domain.InactiveVisible...)
		}
		rows, err := s.st.ListNodes(ctx, store.NodeFilter{Kinds: nodeKinds, Statuses: statuses, Limit: 100_000})
		if err != nil {
			return Timeline{}, err
		}
		affects, err := s.affectsSlugs(ctx, cat)
		if err != nil {
			return Timeline{}, err
		}
		for _, r := range rows {
			lane := laneOf(r.ProjectID)
			if !inLane(lane) {
				continue
			}
			if it, at, ok := timelineNode(r, cat, affects, from, to); ok {
				items = append(items, timedItem{lane: lane, at: at, item: it})
			}
		}
	}

	buckets := map[laneKey][]Bucket{}
	var bucketUnit *string
	if slices.Contains(kinds, domain.KindCommit) && commits != "none" {
		rng := store.CommitRange{From: from, To: to, WithMerges: in.IncludeMerges}
		counts, err := s.st.CommitCounts(ctx, rng)
		if err != nil {
			return Timeline{}, err
		}
		var itemLanes, bucketLanes []uuid.UUID
		withGlobal := false
		for _, c := range counts {
			lane := laneOf(c.ProjectID)
			if !inLane(lane) || c.N == 0 {
				continue
			}
			if commits == "buckets" || (commits == "auto" && c.N > commitBucketThreshold) {
				bucketLanes = append(bucketLanes, lane)
			} else if lane == uuid.Nil {
				withGlobal = true
			} else {
				itemLanes = append(itemLanes, lane)
			}
		}
		if len(bucketLanes) > 0 {
			unit := bucketUnitFor(to.Sub(from))
			bucketUnit = &unit
			rows, err := s.st.CommitBuckets(ctx, rng, unit, bucketLanes)
			if err != nil {
				return Timeline{}, err
			}
			for _, b := range rows {
				lane := laneOf(b.ProjectID)
				buckets[lane] = append(buckets[lane], Bucket{Start: b.Bucket.UTC(), End: bucketEnd(b.Bucket.UTC(), unit), Count: int(b.N)})
			}
		}
		if len(itemLanes) > 0 || withGlobal {
			rows, err := s.st.TimelineCommits(ctx, rng, itemLanes, withGlobal, limit+1)
			if err != nil {
				return Timeline{}, err
			}
			for _, c := range rows {
				items = append(items, timedItem{lane: laneOf(c.ProjectID), at: c.At.UTC(), item: commitItem(c, cat)})
			}
		}
	}

	out := Timeline{From: from, To: to, Bucket: bucketUnit, Lanes: []Lane{}}
	if len(items) > limit {
		// Keep the latest items.
		slices.SortFunc(items, func(a, b timedItem) int { return b.at.Compare(a.at) })
		items, out.Truncated = items[:limit], true
	}
	byLane := map[laneKey][]TimelineItem{}
	slices.SortFunc(items, func(a, b timedItem) int {
		return cmp.Or(a.at.Compare(b.at), strings.Compare(a.item["id"].(string), b.item["id"].(string)))
	})
	for _, it := range items {
		byLane[it.lane] = append(byLane[it.lane], it.item)
	}
	keys := map[laneKey]bool{}
	for k := range byLane {
		keys[k] = true
	}
	for k := range buckets {
		keys[k] = true
	}
	for k := range lanes {
		keys[k] = true
	}
	ordered := make([]laneKey, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	slices.SortFunc(ordered, func(a, b laneKey) int {
		if (a == uuid.Nil) != (b == uuid.Nil) {
			return boolCmp(a == uuid.Nil, b == uuid.Nil)
		}
		return strings.Compare(cat.slug[a], cat.slug[b])
	})
	for _, k := range ordered {
		lane := Lane{Items: byLane[k], CommitBuckets: buckets[k]}
		if lane.Items == nil {
			lane.Items = []TimelineItem{}
		}
		if k != uuid.Nil {
			id := k
			lane.ProjectID, lane.Project = &id, cat.slugOf(&id)
		}
		out.Lanes = append(out.Lanes, lane)
	}
	return out, nil
}

// boolCmp orders false before true.
func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

func bucketUnitFor(d time.Duration) string {
	switch {
	case d <= 14*24*time.Hour:
		return "hour"
	case d <= 180*24*time.Hour:
		return "day"
	case d <= 3*366*24*time.Hour:
		return "week"
	}
	return "month"
}

func bucketEnd(start time.Time, unit string) time.Time {
	switch unit {
	case "hour":
		return start.Add(time.Hour)
	case "day":
		return start.AddDate(0, 0, 1)
	case "week":
		return start.AddDate(0, 0, 7)
	}
	return start.AddDate(0, 1, 0)
}

// timelineNode turns a decision, change or plan into an item when its event
// time (or, for plans, its span) falls into [from, to).
func timelineNode(r store.ListItem, cat *catalog, affects map[uuid.UUID][]string, from, to time.Time) (TimelineItem, time.Time, bool) {
	it := TimelineItem{"id": r.ID.String(), "kind": r.Kind, "title": r.Title, "status": r.Status}
	if c := cat.pathOf(r.ComponentID); c != nil {
		it["component"] = *c
	}
	at := r.ValidFrom.UTC()
	switch domain.Kind(r.Kind) {
	case domain.KindDecision:
		var a domain.DecisionAttrs
		_ = json.Unmarshal(r.Attrs, &a)
		if d, err := time.Parse(time.DateOnly, a.DecidedAt); err == nil {
			at = d.UTC()
		}
	case domain.KindChange:
		var a domain.ChangeAttrs
		_ = json.Unmarshal(r.Attrs, &a)
		it["change_type"], it["breaking"] = a.ChangeType, a.Breaking
		if slugs := affects[r.ID]; len(slugs) > 0 {
			it["affects"] = slugs
		}
	case domain.KindPlan:
		var a domain.PlanAttrs
		_ = json.Unmarshal(r.Attrs, &a)
		at = r.CreatedAt.UTC()
		var end *time.Time
		if d, err := time.Parse(time.DateOnly, a.Due); err == nil {
			e := d.UTC().Add(24*time.Hour - time.Second)
			end = &e
		}
		done := 0
		for _, st := range a.Steps {
			if st.Done {
				done++
			}
		}
		it["at"], it["end"], it["plan_status"], it["steps_done"], it["steps_total"] = at, end, a.PlanStatus, done, len(a.Steps)
		// An open-ended plan runs until the end of the range.
		spanEnd := to
		if end != nil {
			spanEnd = *end
		}
		return it, at, at.Before(to) && !spanEnd.Before(from)
	}
	it["at"] = at
	return it, at, !at.Before(from) && at.Before(to)
}

func commitItem(c store.TimelineCommit, cat *catalog) TimelineItem {
	var a domain.CommitAttrs
	_ = json.Unmarshal(c.Attrs, &a)
	keys := a.TicketKeys
	if keys == nil {
		keys = []string{}
	}
	hash := a.Hash
	if len(hash) > 7 {
		hash = hash[:7]
	}
	it := TimelineItem{
		"id": c.ID.String(), "kind": domain.KindCommit, "title": c.Title, "status": c.Status, "at": c.At.UTC(),
		"hash": hash, "ticket_keys": keys, "merge": a.Merge,
	}
	if p := cat.pathOf(c.ComponentID); p != nil {
		it["component"] = *p
	}
	return it
}

// affectsSlugs maps decision/change ids to the slugs of the projects they
// affect (components roll up to their project).
func (s *Service) affectsSlugs(ctx context.Context, cat *catalog) (map[uuid.UUID][]string, error) {
	edges, err := s.st.AffectsEdges(ctx)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]string{}
	for _, e := range edges {
		target := e.ToID
		if domain.Kind(e.ToKind) == domain.KindComponent && e.ToProjectID != nil {
			target = *e.ToProjectID
		}
		if slug, ok := cat.slug[target]; ok && !slices.Contains(out[e.FromID], slug) {
			out[e.FromID] = append(out[e.FromID], slug)
		}
	}
	return out, nil
}
