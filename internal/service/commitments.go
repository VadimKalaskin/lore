package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Commitment list limits and the context reminder window (ADR-0006).
const (
	defaultCommitmentLimit = 50
	maxCommitmentLimit     = 500
	reminderDays           = 3
	reminderLines          = 5
)

// Commitment status filters accepted by lore_commitments on top of the
// stored commitment_status values.
const (
	CommitmentFilterOverdue = "overdue"
	CommitmentFilterAll     = "all"
)

// UI groups of the Promises tab, in display order.
const (
	GroupOverdue  = "overdue"
	GroupThisWeek = "this_week"
	GroupLater    = "later"
	GroupNoDue    = "no_due"
	GroupDone     = "done"
)

// CommitmentGroups lists the groups of the Promises tab in display order.
func CommitmentGroups() []string {
	return []string{GroupOverdue, GroupThisWeek, GroupLater, GroupNoDue, GroupDone}
}

// CommitmentsInput is the lore_commitments payload.
type CommitmentsInput struct {
	// Status is open (default), done, cancelled, overdue or all.
	Status    string
	Direction string
	// DueBefore keeps commitments due on or before this date (YYYY-MM-DD).
	DueBefore string
	// Counterparty is a case-insensitive substring of the counterparty.
	Counterparty string
	// Project limits the list to that project plus global commitments.
	Project string
	Limit   int
}

// CommitmentItem is one commitment in a list.
type CommitmentItem struct {
	ID               uuid.UUID  `json:"id"`
	Title            string     `json:"title"`
	Summary          string     `json:"summary"`
	Direction        string     `json:"direction"`
	Counterparty     string     `json:"counterparty"`
	Due              *string    `json:"due"`
	CommitmentStatus string     `json:"commitment_status"`
	DoneAt           *string    `json:"done_at"`
	Origin           string     `json:"origin"`
	Overdue          bool       `json:"overdue"`
	Project          *string    `json:"project"`
	ProjectID        *uuid.UUID `json:"project_id"`
	Version          int        `json:"version"`
	UpdatedAt        time.Time  `json:"updated_at"`
	// Group is the Promises-tab group (REST only).
	Group string `json:"group,omitempty"`

	createdAt time.Time
}

// CommitmentsResult is the lore_commitments output.
type CommitmentsResult struct {
	Items []CommitmentItem `json:"items"`
	Total int              `json:"total"`
}

// Commitments lists active commitment nodes filtered as in lore_commitments.
// Order: overdue first, then due ascending (no due last), then newest.
func (s *Service) Commitments(ctx context.Context, in CommitmentsInput) (CommitmentsResult, error) {
	in.Status = strings.ToLower(strings.TrimSpace(in.Status))
	if in.Status == "" {
		in.Status = domain.CommitmentOpen
	}
	statuses := append(domain.CommitmentStatuses(), CommitmentFilterOverdue, CommitmentFilterAll)
	if !slices.Contains(statuses, in.Status) {
		return CommitmentsResult{}, invalid("status %q is not one of %s", in.Status, strings.Join(statuses, ", "))
	}
	if in.Direction != "" && !slices.Contains(domain.Directions(), in.Direction) {
		return CommitmentsResult{}, invalid("direction %q is not one of %s", in.Direction, strings.Join(domain.Directions(), ", "))
	}
	if in.DueBefore != "" {
		if _, err := time.Parse(time.DateOnly, in.DueBefore); err != nil {
			return CommitmentsResult{}, invalid("due_before %q must be YYYY-MM-DD", in.DueBefore)
		}
	}
	switch {
	case in.Limit == 0:
		in.Limit = defaultCommitmentLimit
	case in.Limit < 0 || in.Limit > maxCommitmentLimit:
		return CommitmentsResult{}, invalid("limit must be between 1 and %d", maxCommitmentLimit)
	}
	all, err := s.allCommitments(ctx, in.Project)
	if err != nil {
		return CommitmentsResult{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(in.Counterparty))
	out := CommitmentsResult{Items: []CommitmentItem{}}
	for _, it := range all {
		switch in.Status {
		case CommitmentFilterAll:
		case CommitmentFilterOverdue:
			if !it.Overdue {
				continue
			}
		default:
			if it.CommitmentStatus != in.Status {
				continue
			}
		}
		if in.Direction != "" && it.Direction != in.Direction {
			continue
		}
		if in.DueBefore != "" && (it.Due == nil || *it.Due > in.DueBefore) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(it.Counterparty), needle) {
			continue
		}
		out.Total++
		if len(out.Items) < in.Limit {
			out.Items = append(out.Items, it)
		}
	}
	return out, nil
}

// allCommitments returns every active commitment visible from project
// (all of them when project is empty), sorted for display.
func (s *Service) allCommitments(ctx context.Context, project string) ([]CommitmentItem, error) {
	f := store.NodeFilter{Kinds: []domain.Kind{domain.KindCommitment}, Statuses: []domain.Status{domain.StatusActive}, Limit: 100_000}
	if project != "" {
		sc, err := s.ResolveScope(ctx, project)
		if err != nil {
			return nil, err
		}
		nobody := uuid.Nil
		f.ProjectID, f.WithGlobal = &nobody, true
		if sc.Project != nil {
			f.ProjectID = sc.ProjectID()
		}
	}
	rows, err := s.st.ListNodes(ctx, f)
	if err != nil {
		return nil, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	items := make([]CommitmentItem, 0, len(rows))
	for _, r := range rows {
		a, err := domain.DecodeCommitment(r.Attrs)
		if err != nil {
			return nil, err
		}
		it := CommitmentItem{
			ID: r.ID, Title: r.Title, Summary: r.Summary, Direction: a.Direction, Counterparty: a.Counterparty,
			CommitmentStatus: a.CommitmentStatus, Origin: a.Origin, Overdue: a.Overdue(now),
			Project: cat.slugOf(r.ProjectID), ProjectID: r.ProjectID, Version: int(r.Version), UpdatedAt: r.UpdatedAt,
			createdAt: r.CreatedAt,
		}
		if a.Due != "" {
			due := a.Due
			it.Due = &due
		}
		if a.DoneAt != "" {
			done := a.DoneAt
			it.DoneAt = &done
		}
		items = append(items, it)
	}
	slices.SortStableFunc(items, compareCommitments)
	return items, nil
}

func compareCommitments(a, b CommitmentItem) int {
	switch {
	case a.Overdue != b.Overdue:
		return boolFirst(a.Overdue)
	case a.Due == nil && b.Due != nil:
		return 1
	case a.Due != nil && b.Due == nil:
		return -1
	case a.Due != nil && *a.Due != *b.Due:
		return strings.Compare(*a.Due, *b.Due)
	}
	if c := b.createdAt.Compare(a.createdAt); c != 0 {
		return c
	}
	return strings.Compare(a.ID.String(), b.ID.String())
}

// CommitmentGroup returns the Promises-tab group of an item: done and
// cancelled go to done; open ones by due date relative to today (this week
// = due within the next 7 days).
func CommitmentGroup(it CommitmentItem, now time.Time) string {
	if it.CommitmentStatus != domain.CommitmentOpen {
		return GroupDone
	}
	if it.Due == nil {
		return GroupNoDue
	}
	if it.Overdue {
		return GroupOverdue
	}
	due, ok := domain.DueDate(*it.Due, now.Location())
	if ok && due.Before(domain.Today(now).AddDate(0, 0, 7)) {
		return GroupThisWeek
	}
	return GroupLater
}

// CommitmentBoard is the Promises tab: items in groups, the number of
// overdue ones and every known counterparty for autocomplete.
type CommitmentBoard struct {
	Groups         []CommitmentGroupItems `json:"groups"`
	Counterparties []string               `json:"counterparties"`
	Overdue        int                    `json:"overdue"`
}

// CommitmentGroupItems is one group of the Promises tab.
type CommitmentGroupItems struct {
	Group string           `json:"group"`
	Items []CommitmentItem `json:"items"`
}

// CommitmentBoard groups commitments for the UI. Status defaults to all so
// the done group is filled.
func (s *Service) CommitmentBoard(ctx context.Context, in CommitmentsInput) (CommitmentBoard, error) {
	if in.Status == "" {
		in.Status = CommitmentFilterAll
	}
	if in.Limit == 0 {
		in.Limit = maxCommitmentLimit
	}
	res, err := s.Commitments(ctx, in)
	if err != nil {
		return CommitmentBoard{}, err
	}
	board := CommitmentBoard{Counterparties: []string{}}
	byGroup := map[string]*CommitmentGroupItems{}
	for _, g := range CommitmentGroups() {
		board.Groups = append(board.Groups, CommitmentGroupItems{Group: g, Items: []CommitmentItem{}})
	}
	for i := range board.Groups {
		byGroup[board.Groups[i].Group] = &board.Groups[i]
	}
	now := s.now()
	for _, it := range res.Items {
		it.Group = CommitmentGroup(it, now)
		g := byGroup[it.Group]
		g.Items = append(g.Items, it)
	}
	// Done items: most recently finished first.
	done := byGroup[GroupDone].Items
	slices.SortStableFunc(done, func(a, b CommitmentItem) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	// The overdue count ignores status and limit (the tab badge asks for
	// limit=1) but keeps the other filters.
	overdue := in
	overdue.Status, overdue.Limit = CommitmentFilterOverdue, 1
	od, err := s.Commitments(ctx, overdue)
	if err != nil {
		return CommitmentBoard{}, err
	}
	board.Overdue = od.Total
	if board.Counterparties, err = s.Counterparties(ctx); err != nil {
		return CommitmentBoard{}, err
	}
	return board, nil
}

// Counterparties lists distinct counterparties of active commitments,
// most frequent first (quick-add autocomplete).
func (s *Service) Counterparties(ctx context.Context) ([]string, error) {
	all, err := s.allCommitments(ctx, "")
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	display := map[string]string{}
	for _, it := range all {
		k := strings.ToLower(it.Counterparty)
		if _, ok := display[k]; !ok {
			display[k] = it.Counterparty
		}
		count[k]++
	}
	out := make([]string, 0, len(display))
	for k := range display {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b string) int {
		if count[a] != count[b] {
			return count[b] - count[a]
		}
		return strings.Compare(a, b)
	})
	for i, k := range out {
		out[i] = display[k]
	}
	return out, nil
}

// OverdueCommitments counts open commitments past their due date (Health).
func (s *Service) OverdueCommitments(ctx context.Context) (int, error) {
	res, err := s.Commitments(ctx, CommitmentsInput{Status: CommitmentFilterOverdue, Limit: 1})
	return res.Total, err
}

// commitmentReminders returns the commitments the context bundle reminds
// about (ADR-0006): mine (i_owe), open, overdue or due within reminderDays,
// global or of the scope's project. more counts those beyond reminderLines.
func (s *Service) commitmentReminders(ctx context.Context, sc Scope) (items []CommitmentItem, more int, err error) {
	all, err := s.allCommitments(ctx, "")
	if err != nil {
		return nil, 0, err
	}
	now := s.now()
	horizon := domain.Today(now).AddDate(0, 0, reminderDays)
	for _, it := range all {
		if it.Direction != domain.DirectionIOwe || it.CommitmentStatus != domain.CommitmentOpen || it.Due == nil {
			continue
		}
		if sc.Project != nil && it.ProjectID != nil && *it.ProjectID != sc.Project.ID {
			continue
		}
		due, ok := domain.DueDate(*it.Due, now.Location())
		if !ok || due.After(horizon) {
			continue
		}
		if len(items) == reminderLines {
			more++
			continue
		}
		items = append(items, it)
	}
	return items, more, nil
}

// commitmentL0 renders a reminder line: the "counterparty — what — due"
// summary with an overdue or due-soon tag.
func commitmentL0(it CommitmentItem, now time.Time) string {
	tag := "due soon"
	switch {
	case it.Overdue:
		tag = "OVERDUE"
	case it.Due != nil && *it.Due == now.Format(time.DateOnly):
		tag = "due today"
	}
	text := it.Summary
	if text == "" {
		text = domain.CommitmentSummary(it.Counterparty, it.Title, deref(it.Due))
	}
	n := domain.Node{ID: it.ID, Title: text}
	return l0Line(tag, n, "")
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
