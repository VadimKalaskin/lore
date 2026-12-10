package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Actor is recorded as created_by of curated demo nodes. Drafts are
// proposed as agent:<project> so that the review queue looks real.
const Actor service.Actor = "demo:seed"

// ErrNotEmpty is returned by Seed when the database already holds nodes
// that are not demo nodes and Force is not set.
var ErrNotEmpty = errors.New("database is not empty")

// ErrAlreadySeeded is returned by Seed when demo nodes already exist and
// Force is not set.
var ErrAlreadySeeded = errors.New("demo data is already seeded")

// Options configure Seed.
type Options struct {
	// Root is the directory under which projects are registered
	// (Root/acme-api, ...). Empty means DefaultRoot. Nothing is created
	// on disk.
	Root string
	// Force seeds next to non-demo nodes and replaces earlier demo data.
	Force bool
	// Now anchors relative due dates (default time.Now).
	Now func() time.Time
}

// Report summarises a seed run.
type Report struct {
	Replaced int                 // demo nodes deleted before seeding (Force)
	Created  map[domain.Kind]int // nodes created, by kind
	Drafts   int                 // of which drafts in the review queue
	Root     string
}

// Total is the number of nodes created.
func (r Report) Total() int {
	n := 0
	for _, c := range r.Created {
		n += c
	}
	return n
}

// Seed writes the demo dataset through the service layer, so attrs, links
// and scopes are validated exactly as for agent writes. Project nodes are a
// system kind; they are created directly in the store with validated attrs,
// like `lore projects scan` does, but tagged demo.
func Seed(ctx context.Context, svc *service.Service, opts Options) (Report, error) {
	if opts.Root == "" {
		opts.Root = DefaultRoot
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if !filepath.IsAbs(opts.Root) {
		return Report{}, fmt.Errorf("root %q must be an absolute path", opts.Root)
	}
	rep := Report{Created: map[domain.Kind]int{}, Root: opts.Root}
	inv, err := Inventory(ctx, svc.Store())
	if err != nil {
		return rep, err
	}
	if inv.Other > 0 && !opts.Force {
		return rep, fmt.Errorf("%w: it holds %d non-demo nodes; seed a dedicated database or pass --force to add the demo next to them", ErrNotEmpty, inv.Other)
	}
	if len(inv.Demo) > 0 {
		if !opts.Force {
			return rep, fmt.Errorf("%w (%d demo nodes); run `lore demo reset` first or pass --force to replace them", ErrAlreadySeeded, len(inv.Demo))
		}
		res, err := Reset(ctx, svc.Store())
		if err != nil {
			return rep, fmt.Errorf("replace earlier demo data: %w", err)
		}
		if len(res.Kept) > 0 {
			return rep, fmt.Errorf("cannot replace demo data: non-demo nodes belong to demo projects %s", strings.Join(res.Kept, ", "))
		}
		rep.Replaced = res.Deleted
	}
	s := &seeder{svc: svc, st: svc.Store(), opts: opts, ids: map[string]uuid.UUID{}, kinds: map[string]domain.Kind{}, rep: &rep}
	if err := s.projects(ctx); err != nil {
		return rep, err
	}
	for _, it := range Items() {
		if err := s.item(ctx, it); err != nil {
			return rep, fmt.Errorf("demo item %s: %w", it.Ref, err)
		}
	}
	return rep, nil
}

type seeder struct {
	svc   *service.Service
	st    *store.Store
	opts  Options
	ids   map[string]uuid.UUID // Ref, "project:<slug>", "component:<slug>/<path>"
	kinds map[string]domain.Kind
	rep   *Report
}

func (s *seeder) projects(ctx context.Context) error {
	for _, p := range Projects() {
		if _, err := s.st.ProjectBySlug(ctx, p.Slug); err == nil {
			return fmt.Errorf("project %q already exists and is not a demo project; seed a dedicated database", p.Slug)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		attrs, err := json.Marshal(domain.ProjectAttrs{
			Slug: p.Slug, Paths: []string{filepath.Join(s.opts.Root, p.Slug)}, GitRemote: p.GitRemote,
			Stack: p.Stack, DefaultBranch: p.DefaultBranch,
		})
		if err != nil {
			return err
		}
		if attrs, err = domain.NormalizeAttrs(domain.KindProject, p.Slug, attrs); err != nil {
			return err
		}
		n, err := s.st.CreateNode(ctx, store.NewNode{
			Kind: domain.KindProject, Title: p.Slug, Tags: []string{Tag}, Attrs: attrs,
			CreatedBy: string(Actor), Reason: "demo seed",
		})
		if err != nil {
			return fmt.Errorf("project %s: %w", p.Slug, err)
		}
		s.set("project:"+p.Slug, n.ID, domain.KindProject)
		for _, c := range p.Components {
			attrs, err := json.Marshal(domain.ComponentAttrs{Path: c.Path, Stack: c.Stack})
			if err != nil {
				return err
			}
			id, err := s.remember(ctx, service.WriteInput{
				Kind: string(domain.KindComponent), Title: c.Path, Project: p.Slug, Attrs: attrs, Tags: []string{Tag},
			})
			if err != nil {
				return fmt.Errorf("component %s/%s: %w", p.Slug, c.Path, err)
			}
			s.set("component:"+p.Slug+"/"+c.Path, id, domain.KindComponent)
		}
	}
	// Structural depends_on edges, once every project and component exists.
	for _, p := range Projects() {
		if err := s.dependsOn(ctx, "project:"+p.Slug, p.DependsOn); err != nil {
			return err
		}
		for _, c := range p.Components {
			if err := s.dependsOn(ctx, "component:"+p.Slug+"/"+c.Path, c.DependsOn); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *seeder) dependsOn(ctx context.Context, from string, targets []string) error {
	var links []domain.Link
	for _, t := range targets {
		ref := "project:" + t
		if strings.Contains(t, "/") {
			ref = "component:" + t
		}
		id, ok := s.ids[ref]
		if !ok {
			return fmt.Errorf("%s depends on unknown %s", from, t)
		}
		links = append(links, domain.Link{Type: domain.EdgeDependsOn, ToID: id})
	}
	if len(links) == 0 {
		return nil
	}
	return s.st.AddLinks(ctx, s.ids[from], links, string(Actor))
}

func (s *seeder) set(ref string, id uuid.UUID, k domain.Kind) {
	s.ids[ref], s.kinds[ref] = id, k
	s.rep.Created[k]++
}

// scopeRef turns an item scope into the project argument of a write: the
// slug for project scope, the component's absolute path for component scope.
func (s *seeder) scopeRef(scope string) string {
	if slug, comp, ok := strings.Cut(scope, "/"); ok {
		return filepath.Join(s.opts.Root, slug, filepath.FromSlash(comp))
	}
	return scope
}

func (s *seeder) item(ctx context.Context, it Item) error {
	attrs, err := s.attrs(it)
	if err != nil {
		return err
	}
	in := service.WriteInput{
		Kind: string(it.Kind), Title: it.Title, Summary: it.Summary, Body: it.Body, Project: s.scopeRef(it.Scope),
		Attrs: attrs, Tags: append([]string{Tag}, it.Tags...),
	}
	for _, l := range it.Links {
		id, ok := s.ids[l.To]
		if !ok {
			return fmt.Errorf("link %s to unknown ref %q", l.Type, l.To)
		}
		in.Links = append(in.Links, service.LinkInput{Type: string(l.Type), ToID: id.String()})
	}
	var id uuid.UUID
	switch {
	case it.Draft:
		in.Evidence = it.Evidence
		in.Force = true // drafts may resemble active nodes on purpose
		if it.UpdateOf != "" {
			old, ok := s.ids[it.UpdateOf]
			if !ok {
				return fmt.Errorf("update_of unknown ref %q", it.UpdateOf)
			}
			in.UpdateOf = old.String()
		}
		res, err := s.svc.Propose(ctx, in, service.AgentActor(projectOf(it.Scope)))
		if err != nil {
			return err
		}
		id = *res.ID
		s.rep.Drafts++
	case it.Supersedes != "":
		old, ok := s.ids[it.Supersedes]
		if !ok {
			return fmt.Errorf("supersedes unknown ref %q", it.Supersedes)
		}
		n, err := s.svc.Supersede(ctx, old, in, it.Reason, Actor)
		if err != nil {
			return err
		}
		id = n.ID
	default:
		if id, err = s.remember(ctx, in); err != nil {
			return err
		}
	}
	s.set(it.Ref, id, it.Kind)
	return nil
}

// remember writes an active node and fails on duplicate candidates: the
// dataset must not contain near-duplicates.
func (s *seeder) remember(ctx context.Context, in service.WriteInput) (uuid.UUID, error) {
	res, err := s.svc.Remember(ctx, in, Actor)
	if err != nil {
		return uuid.Nil, err
	}
	if res.ID == nil {
		titles := make([]string, len(res.DuplicateCandidates))
		for i, c := range res.DuplicateCandidates {
			titles[i] = fmt.Sprintf("%q", c.Title)
		}
		return uuid.Nil, fmt.Errorf("%q looks like a duplicate of %s", in.Title, strings.Join(titles, ", "))
	}
	return *res.ID, nil
}

// attrs encodes the item's attrs and applies DueInDays.
func (s *seeder) attrs(it Item) (json.RawMessage, error) {
	return encodeAttrs(it, s.opts.Now())
}

func encodeAttrs(it Item, now time.Time) (json.RawMessage, error) {
	raw, err := json.Marshal(it.Attrs)
	if err != nil {
		return nil, fmt.Errorf("encode attrs: %w", err)
	}
	if it.DueInDays == nil {
		return raw, nil
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m["due"] = now.AddDate(0, 0, *it.DueInDays).Format(time.DateOnly)
	return json.Marshal(m)
}

func projectOf(scope string) string {
	slug, _, _ := strings.Cut(scope, "/")
	return slug
}

// Inv is what the database holds, split into demo and other nodes.
type Inv struct {
	Demo  []store.ListItem
	Other int
}

var allStatuses = []domain.Status{
	domain.StatusDraft, domain.StatusActive, domain.StatusSuperseded, domain.StatusArchived, domain.StatusRejected,
}

// Inventory lists every node of every kind and status and separates the
// demo-tagged ones.
func Inventory(ctx context.Context, st *store.Store) (Inv, error) {
	var inv Inv
	rows, err := st.ListNodes(ctx, store.NodeFilter{Kinds: domain.Kinds, Statuses: allStatuses, Limit: 1_000_000})
	if err != nil {
		return inv, err
	}
	for _, r := range rows {
		if slices.Contains(r.Tags, Tag) {
			inv.Demo = append(inv.Demo, r)
		} else {
			inv.Other++
		}
	}
	return inv, nil
}

// ResetReport summarises a reset.
type ResetReport struct {
	Deleted int
	// Kept lists demo projects/components that were not deleted because
	// non-demo nodes belong to them.
	Kept []string
}

// Reset hard-deletes every demo-tagged node with its versions and edges
// (store.Purge; the service layer only archives, and archived demo nodes
// would still show up in history, graphs and include_inactive searches).
// Non-demo nodes are never touched; edges from them to demo nodes go away
// with the demo nodes. A demo project or component that non-demo nodes
// belong to is kept and reported.
func Reset(ctx context.Context, st *store.Store) (ResetReport, error) {
	var rep ResetReport
	rows, err := st.ListNodes(ctx, store.NodeFilter{Kinds: domain.Kinds, Statuses: allStatuses, Limit: 1_000_000})
	if err != nil {
		return rep, err
	}
	demo := map[uuid.UUID]store.ListItem{}
	for _, r := range rows {
		if slices.Contains(r.Tags, Tag) {
			demo[r.ID] = r
		}
	}
	// Owners referenced by non-demo nodes must stay (project_id/component_id
	// foreign keys).
	pinned := map[uuid.UUID]bool{}
	for _, r := range rows {
		if _, ok := demo[r.ID]; ok {
			continue
		}
		for _, id := range []*uuid.UUID{r.ProjectID, r.ComponentID} {
			if id != nil {
				pinned[*id] = true
			}
		}
	}
	// Leaves first, then components, then projects.
	order := func(k string) int {
		switch domain.Kind(k) {
		case domain.KindProject:
			return 2
		case domain.KindComponent:
			return 1
		}
		return 0
	}
	items := make([]store.ListItem, 0, len(demo))
	for _, r := range demo {
		items = append(items, r)
	}
	slices.SortFunc(items, func(a, b store.ListItem) int { return order(a.Kind) - order(b.Kind) })
	for _, r := range items {
		if pinned[r.ID] {
			name := r.Title
			if domain.Kind(r.Kind) == domain.KindComponent && r.ProjectID != nil {
				if p, ok := demo[*r.ProjectID]; ok {
					name = path.Join(p.Title, r.Title)
				}
				pinned[*r.ProjectID] = true // its project must stay too
			}
			rep.Kept = append(rep.Kept, name)
			continue
		}
		if err := st.Purge(ctx, r.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return rep, fmt.Errorf("delete %s %q: %w", r.Kind, r.Title, err)
		}
		rep.Deleted++
	}
	return rep, nil
}
