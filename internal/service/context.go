package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
)

// Context bundle defaults.
const (
	DefaultContextTokens = 4000
	SessionStartTokens   = 1500
	recentChangesWindow  = 14 * 24 * time.Hour
	// Candidate caps per section. The token budget decides how many of them
	// are shown and at which detail level (ADR-0003).
	contextDecisions = 30
	contextPlans     = 30
	contextChanges   = 30
	// autoL1Decisions is how many top decisions keep key fields in auto mode.
	autoL1Decisions = 3
)

// Detail selects how items of the context bundle are rendered:
// L0 is one line (title + summary), L1 adds the key fields of the kind.
type Detail string

// Detail levels accepted by lore_context.
const (
	DetailAuto Detail = "auto"
	DetailL0   Detail = "l0"
	DetailL1   Detail = "l1"
)

// ParseDetail validates a detail level; empty means auto.
func ParseDetail(s string) (Detail, error) {
	switch d := Detail(strings.ToLower(strings.TrimSpace(s))); d {
	case "":
		return DetailAuto, nil
	case DetailAuto, DetailL0, DetailL1:
		return d, nil
	}
	return "", invalid("detail %q is not one of auto, l0, l1", s)
}

// ContextInput is the lore_context payload.
type ContextInput struct {
	Project   string
	Task      string
	Paths     []string
	MaxTokens int
	// Detail is auto (default), l0 or l1.
	Detail string
}

// ContextResult is a rendered bundle plus metadata.
type ContextResult struct {
	Project   *string `json:"project"`
	Component *string `json:"component"`
	Tokens    int     `json:"tokens"`
	MaxTokens int     `json:"max_tokens"`
	Truncated bool    `json:"truncated"`
	Markdown  string  `json:"markdown"`
	// Items counts the knowledge items in the bundle (eval, ADR-0003 DoD).
	Items int `json:"-"`
}

type bundleMode int

const (
	modeFull         bundleMode = iota // lore_context
	modeSessionStart                   // SessionStart hook
)

// Context builds the lore_context bundle.
func (s *Service) Context(ctx context.Context, in ContextInput) (ContextResult, error) {
	if in.MaxTokens <= 0 {
		in.MaxTokens = DefaultContextTokens
	}
	return s.bundle(ctx, in, modeFull)
}

// SessionContext builds the SessionStart bundle for a cwd: must-conventions,
// active plans and breaking changes of the last 14 days.
func (s *Service) SessionContext(ctx context.Context, cwd string) (ContextResult, error) {
	return s.bundle(ctx, ContextInput{Project: cwd, MaxTokens: SessionStartTokens}, modeSessionStart)
}

// item is one bundle entry with its two renderings.
type item struct {
	l0, l1 string
	full   bool // rendered as l1
}

func (it *item) line() string {
	if it.full {
		return it.l1
	}
	return it.l0
}

type section struct {
	title string
	items []*item
	// omitted counts items dropped to fit the budget.
	omitted int
	// more is a closing line for items left out by the section's own cap.
	more string
}

func (sec *section) add(l0, l1 string, full bool) {
	sec.items = append(sec.items, &item{l0: l0, l1: l1, full: full})
}

func (s *Service) bundle(ctx context.Context, in ContextInput, mode bundleMode) (ContextResult, error) {
	detail, err := ParseDetail(in.Detail)
	if err != nil {
		return ContextResult{}, err
	}
	// full reports whether an item starts at L1; auto keeps key fields for
	// must-conventions and the top decisions only.
	full := func(important bool) bool {
		return detail == DetailL1 || detail == DetailAuto && important
	}
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return ContextResult{}, err
	}
	res := ContextResult{MaxTokens: in.MaxTokens}
	if slug := sc.Slug(); slug != "" {
		res.Project = &slug
	}
	if cp := sc.ComponentPath(); cp != "" {
		res.Component = &cp
	}

	// Conventions: resolve once per requested path, keep first occurrence.
	paths := in.Paths
	if len(paths) == 0 {
		paths = []string{""}
	}
	var convs []domain.ResolvedConvention
	var conflicts []domain.Conflict
	seen := map[uuid.UUID]bool{}
	for _, p := range paths {
		r, _, err := s.resolve(ctx, sc, p)
		if err != nil {
			return ContextResult{}, err
		}
		for _, c := range r.Conventions {
			if !seen[c.Node.ID] {
				seen[c.Node.ID] = true
				convs = append(convs, c)
			}
		}
		conflicts = append(conflicts, r.Conflicts...)
	}
	must := &section{title: "Conventions — must"}
	should := &section{title: "Conventions — should"}
	for _, c := range convs {
		if c.Attrs.Enforcement == domain.EnforcementMust {
			must.add(conventionL0(c), conventionLine(c), full(true))
		} else if mode == modeFull {
			should.add(conventionL0(c), conventionLine(c), full(false))
		}
	}

	work := &section{title: "Recent work"}
	if sc.Project != nil {
		recent, err := s.Resume(ctx, sc.Slug(), 0, true)
		if err != nil {
			return ContextResult{}, err
		}
		for _, v := range recent.Items[:min(5, len(recent.Items))] {
			line := fmt.Sprintf("- %s · v%d · %s · id %s", v.Title, v.Version, v.Updated, v.ID)
			if v.Stale {
				line += " · stale"
			}
			body := []rune(strings.Join(strings.Fields(v.Body), " "))
			work.add(line, line+" · "+string(body[:min(len(body), 380)]), full(true))
		}
	}
	var ids []uuid.UUID // non-convention nodes in the bundle
	decisions := &section{title: "Decisions"}
	if mode == modeFull {
		ds, err := s.contextDecisions(ctx, sc, in.Task)
		if err != nil {
			return ContextResult{}, err
		}
		for i, d := range ds {
			ids = append(ids, d.ID)
			other := s.otherProject(ctx, d, sc)
			decisions.add(decisionL0(d, other), decisionLine(d, other), full(i < autoL1Decisions))
		}
	}

	plans := &section{title: "Active plans"}
	ps, err := s.st.Scoped(ctx, []domain.Kind{domain.KindPlan}, sc.ProjectID(), time.Time{}, 100)
	if err != nil {
		return ContextResult{}, err
	}
	for _, p := range ps {
		var a domain.PlanAttrs
		_ = json.Unmarshal(p.Attrs, &a)
		if a.PlanStatus != "active" {
			continue
		}
		if len(plans.items) == contextPlans {
			break
		}
		ids = append(ids, p.ID)
		plans.add(l0Line("", p, ""), planLine(p, a), full(false))
	}

	changes := &section{title: "Recent changes (14 days)"}
	if mode == modeSessionStart {
		changes.title = "Breaking changes (14 days)"
	}
	cs, err := s.recentChanges(ctx, sc, mode == modeSessionStart)
	if err != nil {
		return ContextResult{}, err
	}
	for _, c := range cs {
		ids = append(ids, c.n.ID)
		changes.add(c.l0(), c.l1(), full(false))
	}

	// Reminder of my own promises (ADR-0006): always L0, at most 5 lines.
	commitments := &section{title: "My commitments"}
	reminders, more, err := s.commitmentReminders(ctx, sc)
	if err != nil {
		return ContextResult{}, err
	}
	for _, it := range reminders {
		ids = append(ids, it.ID)
		line := commitmentL0(it, s.now())
		commitments.add(line, line, false)
	}
	if more > 0 {
		commitments.more = fmt.Sprintf("- … %d more due soon or overdue (lore_commitments).", more)
	}

	warnings := &section{title: "Warnings"}
	warn := func(line string) { warnings.add(line, line, true) }
	for _, cf := range dedupConflicts(conflicts) {
		warn(fmt.Sprintf(
			"- Conflict: %d active conventions share key `%s` (%s) at %s level: %s — supersede or archive all but one.",
			len(cf.IDs), cf.Key, cf.Category, cf.Level, joinIDs(cf.IDs)))
	}

	bundled := make([]uuid.UUID, 0, len(convs)+len(ids))
	for _, c := range convs {
		bundled = append(bundled, c.Node.ID)
	}
	bundled = append(bundled, ids...)
	contra, err := s.st.Contradictions(ctx, bundled)
	if err != nil {
		return ContextResult{}, err
	}
	for _, e := range contra {
		warn(fmt.Sprintf("- Contradiction: %s contradicts %s — check both before relying on either.", e.FromID, e.ToID))
	}

	header := contextHeader(sc, in.Project)
	render := func() string {
		var b strings.Builder
		b.WriteString(header)
		for _, sec := range []*section{must, work, should, decisions, plans, changes, commitments, warnings} {
			writeSection(&b, sec)
		}
		return strings.TrimRight(b.String(), "\n") + "\n"
	}
	md := render()
	over := func() bool { return domain.EstimateTokens(md) > in.MaxTokens }
	// Over budget, first demote L1 → L0 (ADR-0003), lowest priority first:
	// changes, plans, decisions, should, must; within a section from the end.
	// An explicit l1 request keeps key fields and only drops items.
	demote := []*section{changes, plans, decisions, should, work, must}
	if detail == DetailL1 {
		demote = nil
	}
	for _, sec := range demote {
		for i := len(sec.items) - 1; i >= 0 && over(); i-- {
			if it := sec.items[i]; it.full && it.l0 != it.l1 {
				it.full = false
				res.Truncated = true
				md = render()
			}
		}
	}
	// Then drop items: changes, plans, decisions, commitment
	// reminders (ADR-0006), should-rules. Must-conventions are never dropped.
	trimOrder := []*section{changes, plans, decisions, commitments, should, work}
	for over() {
		trimmed := false
		for _, sec := range trimOrder {
			if len(sec.items) > 0 {
				sec.items = sec.items[:len(sec.items)-1]
				sec.omitted++
				trimmed = true
				break
			}
		}
		res.Truncated = res.Truncated || trimmed
		if !trimmed {
			warn(fmt.Sprintf("- Must-conventions alone exceed max_tokens=%d; nothing else fits.", in.MaxTokens))
			md = render()
			break
		}
		md = render()
	}
	if mode == modeSessionStart && len(work.items) == 0 && len(must.items) == 0 && len(plans.items) == 0 &&
		len(changes.items) == 0 && len(commitments.items) == 0 && len(warnings.items) == 0 {
		// Nothing worth injecting into a fresh session.
		md = ""
	}
	res.Markdown = md
	res.Tokens = domain.EstimateTokens(md)
	for _, sec := range []*section{must, work, should, decisions, plans, changes, commitments} {
		res.Items += len(sec.items)
	}
	return res, nil
}

func contextHeader(sc Scope, ref string) string {
	var b strings.Builder
	switch {
	case sc.Project == nil && sc.Unknown:
		fmt.Fprintf(&b, "# Lore context\nNo registered project for `%s`; showing global knowledge only.\n\n", ref)
	case sc.Project == nil:
		b.WriteString("# Lore context (global)\n\n")
	default:
		var a domain.ProjectAttrs
		_ = json.Unmarshal(sc.Project.Attrs, &a)
		name := a.Slug
		if cp := sc.ComponentPath(); cp != "" {
			name += " › " + cp
		}
		fmt.Fprintf(&b, "# Lore context: %s\n", name)
		var facts []string
		if len(a.Stack) > 0 {
			facts = append(facts, "stack: "+strings.Join(a.Stack, ", "))
		}
		if a.DefaultBranch != "" {
			facts = append(facts, "default branch: "+a.DefaultBranch)
		}
		line := fmt.Sprintf("Project `%s` (id: %s)", a.Slug, sc.Project.ID)
		if len(facts) > 0 {
			line += " — " + strings.Join(facts, "; ")
		}
		b.WriteString(line + ".\n")
		if sc.Component != nil {
			fmt.Fprintf(&b, "Component `%s` (id: %s).\n", sc.ComponentPath(), sc.Component.ID)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func writeSection(b *strings.Builder, sec *section) {
	if len(sec.items) == 0 && sec.omitted == 0 {
		return
	}
	fmt.Fprintf(b, "## %s\n", sec.title)
	for _, it := range sec.items {
		b.WriteString(it.line())
		b.WriteString("\n")
	}
	if sec.omitted > 0 {
		fmt.Fprintf(b, "- … %d more omitted to fit the token budget (use lore_search).\n", sec.omitted)
	} else if sec.more != "" {
		b.WriteString(sec.more + "\n")
	}
	b.WriteString("\n")
}

func conventionLine(c domain.ResolvedConvention) string {
	rule := strings.TrimSpace(c.Attrs.Rule)
	if rule == "" {
		rule = c.Node.Title
	}
	level := string(c.Level)
	if len(c.Attrs.AppliesToPaths) > 0 {
		level = "paths: " + strings.Join(c.Attrs.AppliesToPaths, ", ")
		if c.Conditional {
			level = "only for " + strings.Join(c.Attrs.AppliesToPaths, ", ")
		}
	}
	return fmt.Sprintf("- [%s] %s _(%s; id: %s)_", c.Attrs.Category, oneLine(rule, 300), level, c.Node.ID)
}

// l0Line renders the L0 form of a node: tags, then title and summary in at
// most domain.MaxSummaryRunes, then the meta (always the id).
func l0Line(tags string, n domain.Node, meta string) string {
	text := n.Title
	// The summary goes after the title if a useful part of it fits.
	const minSummaryRunes = 24
	sum := strings.TrimSpace(n.Summary)
	if sum != "" && !strings.EqualFold(sum, n.Title) &&
		domain.MaxSummaryRunes-len([]rune(n.Title))-3 >= min(minSummaryRunes, len([]rune(sum))) {
		text += " — " + sum
	}
	line := "- "
	if tags != "" {
		line += "[" + tags + "] "
	}
	m := "id: " + n.ID.String()
	if meta != "" {
		m = meta + "; " + m
	}
	return line + domain.Clip(text, domain.MaxSummaryRunes) + " _(" + m + ")_"
}

// conventionL0 keeps the path condition even at L0: without it a
// conditional rule would read as applying everywhere.
func conventionL0(c domain.ResolvedConvention) string {
	n := c.Node
	n.Title = strings.TrimSpace(c.Attrs.Rule)
	if n.Title == "" {
		n.Title = c.Node.Title
	}
	meta := ""
	if c.Conditional {
		meta = "only for " + strings.Join(c.Attrs.AppliesToPaths, ", ")
	}
	return l0Line(string(c.Attrs.Category), n, meta)
}

func (s *Service) contextDecisions(ctx context.Context, sc Scope, task string) ([]domain.Node, error) {
	var out []domain.Node
	seen := map[uuid.UUID]bool{}
	if strings.TrimSpace(task) != "" {
		r, err := s.search.Search(ctx, search.Query{
			Text: task, ProjectID: sc.ProjectID(), Kinds: []domain.Kind{domain.KindDecision}, Limit: 2 * contextDecisions,
		})
		if err != nil {
			return nil, err
		}
		ids := make([]uuid.UUID, len(r.Hits))
		for i, h := range r.Hits {
			ids[i] = h.ID
		}
		nodes, err := s.st.GetNodes(ctx, ids)
		if err != nil {
			return nil, err
		}
		order := map[uuid.UUID]int{}
		for i, id := range ids {
			order[id] = i
		}
		slices.SortFunc(nodes, func(a, b domain.Node) int { return order[a.ID] - order[b.ID] })
		// Search spans all projects (S2), the bundle does not (
		// 8): keep global decisions, the project's own and those affecting it.
		affecting := map[uuid.UUID]bool{}
		if sc.Project != nil && len(ids) > 0 {
			if affecting, err = s.st.AffectingProject(ctx, ids, sc.Project.ID); err != nil {
				return nil, err
			}
		}
		for _, n := range nodes {
			inScope := n.ProjectID == nil || sc.Project != nil && *n.ProjectID == sc.Project.ID || affecting[n.ID]
			if !inScope || len(out) == contextDecisions {
				continue
			}
			seen[n.ID] = true
			out = append(out, n)
		}
	}
	if len(out) < contextDecisions {
		recent, err := s.st.Scoped(ctx, []domain.Kind{domain.KindDecision}, sc.ProjectID(), time.Time{}, contextDecisions*2)
		if err != nil {
			return nil, err
		}
		for _, n := range recent {
			if len(out) == contextDecisions {
				break
			}
			if !seen[n.ID] {
				seen[n.ID] = true
				out = append(out, n)
			}
		}
	}
	return out, nil
}

// otherProject returns the slug of n's project when it differs from the
// scope's (decisions found across projects, S2).
func (s *Service) otherProject(ctx context.Context, n domain.Node, sc Scope) string {
	if n.ProjectID == nil || sc.Project != nil && *n.ProjectID == sc.Project.ID {
		return ""
	}
	p, err := s.st.GetNode(ctx, *n.ProjectID)
	if err != nil {
		return ""
	}
	var pa domain.ProjectAttrs
	_ = json.Unmarshal(p.Attrs, &pa)
	return pa.Slug
}

func decisionL0(n domain.Node, otherProject string) string {
	meta := ""
	if otherProject != "" {
		meta = "project: " + otherProject
	}
	return l0Line("", n, meta)
}

// decisionLine is the L1 form: the decision itself and the first sentence
// of its consequences.
func decisionLine(n domain.Node, otherProject string) string {
	var a domain.DecisionAttrs
	_ = json.Unmarshal(n.Attrs, &a)
	summary := a.Decision
	if summary == "" {
		summary = n.Summary
	}
	if summary == "" {
		summary = firstLine(n.Body)
	}
	line := "- " + n.Title
	if summary != "" && summary != n.Title {
		line += " — " + oneLine(summary, 200)
	}
	if c := domain.FirstSentence(a.Consequences); c != "" {
		line += " Consequences: " + oneLine(c, 160)
	}
	meta := []string{"id: " + n.ID.String()}
	if otherProject != "" {
		meta = append(meta, "project: "+otherProject)
	}
	if a.DecidedAt != "" {
		meta = append(meta, a.DecidedAt)
	} else {
		meta = append(meta, n.CreatedAt.Format(time.DateOnly))
	}
	return line + " _(" + strings.Join(meta, "; ") + ")_"
}

func planLine(n domain.Node, a domain.PlanAttrs) string {
	line := "- " + n.Title
	if a.Goal != "" {
		line += " — " + oneLine(a.Goal, 160)
	}
	if len(a.Steps) > 0 {
		done := 0
		for _, st := range a.Steps {
			if st.Done {
				done++
			}
		}
		line += fmt.Sprintf("; steps %d/%d done", done, len(a.Steps))
		for _, st := range a.Steps {
			if !st.Done {
				line += "; next: " + oneLine(st.Text, 120)
				break
			}
		}
	}
	if a.Due != "" {
		line += "; due " + a.Due
	}
	return line + " _(id: " + n.ID.String() + ")_"
}

// change is a recent change node prepared for the bundle.
type change struct {
	n     domain.Node
	a     domain.ChangeAttrs
	other bool // comes from another project and affects this one
}

func (c change) l0() string {
	tags, meta := "", ""
	if c.a.Breaking {
		tags = "BREAKING"
	}
	if c.other {
		meta = "affects this project"
	}
	return l0Line(tags, c.n, meta)
}

// l1 adds change type, the affects marker and the affected list.
func (c change) l1() string {
	var tags []string
	if c.a.Breaking {
		tags = append(tags, "BREAKING")
	}
	tags = append(tags, c.a.ChangeType)
	line := fmt.Sprintf("- [%s] %s", strings.Join(tags, ", "), c.n.Title)
	if c.other {
		line += " — affects this project"
	}
	if len(c.a.Affected) > 0 {
		line += "; affected: " + oneLine(strings.Join(c.a.Affected, ", "), 160)
	}
	return line + fmt.Sprintf(" _(id: %s; %s)_", c.n.ID, c.n.CreatedAt.Format(time.DateOnly))
}

func (s *Service) recentChanges(ctx context.Context, sc Scope, breakingOnly bool) ([]change, error) {
	since := s.now().Add(-recentChangesWindow)
	nodes, err := s.st.Scoped(ctx, []domain.Kind{domain.KindChange}, sc.ProjectID(), since, 100)
	if err != nil {
		return nil, err
	}
	affecting := map[uuid.UUID]bool{}
	if sc.Project != nil && len(nodes) > 0 {
		ids := make([]uuid.UUID, len(nodes))
		for i, n := range nodes {
			ids[i] = n.ID
		}
		affecting, err = s.st.AffectingProject(ctx, ids, sc.Project.ID)
		if err != nil {
			return nil, err
		}
	}
	var cs []change
	for _, n := range nodes {
		var a domain.ChangeAttrs
		_ = json.Unmarshal(n.Attrs, &a)
		if breakingOnly && !a.Breaking {
			continue
		}
		other := affecting[n.ID] && (n.ProjectID == nil || sc.Project == nil || *n.ProjectID != sc.Project.ID)
		cs = append(cs, change{n: n, a: a, other: other})
	}
	// Breaking first, then changes coming from other projects, then newest.
	slices.SortStableFunc(cs, func(x, y change) int {
		if x.a.Breaking != y.a.Breaking {
			return boolFirst(x.a.Breaking)
		}
		if x.other != y.other {
			return boolFirst(x.other)
		}
		return y.n.CreatedAt.Compare(x.n.CreatedAt)
	})
	if len(cs) > contextChanges {
		cs = cs[:contextChanges]
	}
	return cs, nil
}

func boolFirst(a bool) int {
	if a {
		return -1
	}
	return 1
}

func dedupConflicts(cs []domain.Conflict) []domain.Conflict {
	seen := map[string]bool{}
	var out []domain.Conflict
	for _, c := range cs {
		k := joinIDs(c.IDs)
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

func joinIDs(ids []uuid.UUID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = id.String()
	}
	return strings.Join(s, ", ")
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(l, "#>-* "))
		if l != "" {
			return l
		}
	}
	return ""
}

func oneLine(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}
