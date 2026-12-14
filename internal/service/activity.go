package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Team activity limits (ADR-0010).
const (
	DefaultActivityDays = 7
	MaxActivityDays     = 90
	// activityScan caps the commits read for one digest.
	activityScan = 3000
	// DefaultActivityRecent is how many latest commits each author shows.
	DefaultActivityRecent = 3
	maxActivityRecent     = 20
	maxActivityAreas      = 5
	maxActivityTickets    = 10
	maxActivityBranches   = 5
	// contextActivityAuthors caps the authors listed in a context bundle.
	contextActivityAuthors = 6
)

// ActivityInput is the lore_activity payload.
type ActivityInput struct {
	// Project is a slug or an absolute path; empty means every project.
	Project string
	// Path narrows to commits touching a file or directory (absolute or
	// project-relative); it needs a project.
	Path string
	// Days is the window, 1..90 (default 7).
	Days int
	// Author keeps authors whose name contains it (case-insensitive).
	Author string
	// Recent is how many latest commits to list per author (default 3, max 20).
	Recent int
}

// ActivityResult is a digest of recent commits grouped by author.
type ActivityResult struct {
	Project   *string `json:"project"`
	Component *string `json:"component"`
	Path      string  `json:"path,omitempty"`
	Days      int     `json:"days"`
	Since     string  `json:"since"`
	Commits   int     `json:"commits"`
	// Authors is sorted by commit count, most active first.
	Authors []AuthorActivity `json:"authors"`
	// Truncated is set when the window holds more commits than one digest reads.
	Truncated bool `json:"truncated"`
}

// AuthorActivity is what one person committed in the window.
type AuthorActivity struct {
	Author  string    `json:"author"`
	Commits int       `json:"commits"`
	LastAt  time.Time `json:"last_at"`
	// Projects is set when the digest spans several projects.
	Projects []string      `json:"projects,omitempty"`
	Areas    []AreaCount   `json:"areas"`
	Tickets  []string      `json:"tickets,omitempty"`
	Branches []string      `json:"branches,omitempty"`
	Recent   []CommitBrief `json:"recent"`
}

// AreaCount is a component or top-level directory and the commits touching it.
type AreaCount struct {
	Area    string `json:"area"`
	Commits int    `json:"commits"`
}

// CommitBrief is one commit in an activity digest.
type CommitBrief struct {
	ID      uuid.UUID `json:"id"`
	Hash    string    `json:"hash"`
	Subject string    `json:"subject"`
	At      time.Time `json:"at"`
	Branch  string    `json:"branch,omitempty"`
	Project string    `json:"project,omitempty"`
}

// Activity summarises who committed what and where in the last days
// (lore_activity): commits grouped by author, with the areas they touched,
// the tickets they referenced and their latest commits.
func (s *Service) Activity(ctx context.Context, in ActivityInput) (ActivityResult, error) {
	if in.Days == 0 {
		in.Days = DefaultActivityDays
	}
	if in.Days < 1 || in.Days > MaxActivityDays {
		return ActivityResult{}, invalid("days %d is out of range 1..%d", in.Days, MaxActivityDays)
	}
	if in.Recent == 0 {
		in.Recent = DefaultActivityRecent
	}
	if in.Recent < 0 || in.Recent > maxActivityRecent {
		return ActivityResult{}, invalid("recent %d is out of range 0..%d", in.Recent, maxActivityRecent)
	}
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return ActivityResult{}, err
	}
	since := s.now().AddDate(0, 0, -in.Days)
	res := ActivityResult{Days: in.Days, Since: since.Format(time.DateOnly), Authors: []AuthorActivity{}}
	if slug := sc.Slug(); slug != "" {
		res.Project = &slug
	}
	if cp := sc.ComponentPath(); cp != "" {
		res.Component = &cp
	}
	if sc.Unknown {
		// A path outside every project has no commits of its own.
		return res, nil
	}
	if in.Path != "" {
		if sc.Project == nil {
			return ActivityResult{}, invalid("path needs a project; pass the project slug or the absolute path of the file")
		}
		if res.Path, err = sc.RelativeTo(in.Path); err != nil {
			return ActivityResult{}, err
		}
	} else if sc.Component != nil {
		// A cwd inside a component means "what happened here".
		res.Path = sc.ComponentPath()
	}
	rows, err := s.st.RecentCommits(ctx, sc.ProjectID(), since, activityScan+1)
	if err != nil {
		return ActivityResult{}, err
	}
	if len(rows) > activityScan {
		rows, res.Truncated = rows[:activityScan], true
	}
	names, err := s.areaNames(ctx)
	if err != nil {
		return ActivityResult{}, err
	}
	byAuthor := map[string]*authorAcc{}
	var order []*authorAcc
	needle := strings.ToLower(strings.TrimSpace(in.Author))
	for _, r := range rows {
		var a domain.CommitAttrs
		if json.Unmarshal(r.Attrs, &a) != nil {
			continue
		}
		author := strings.Join(strings.Fields(a.Author), " ")
		if author == "" {
			author = "unknown"
		}
		key := strings.ToLower(author)
		if needle != "" && !strings.Contains(key, needle) {
			continue
		}
		inComponent := in.Path == "" && sc.Component != nil && r.ComponentID != nil && *r.ComponentID == sc.Component.ID
		if res.Path != "" && !inComponent && !touches(a.Files, res.Path) {
			continue
		}
		acc := byAuthor[key]
		if acc == nil {
			acc = &authorAcc{AuthorActivity: AuthorActivity{Author: author, LastAt: r.At}, areas: map[string]int{}}
			byAuthor[key] = acc
			order = append(order, acc)
		}
		res.Commits++
		acc.add(r, a, names, in.Recent, sc.Project == nil)
	}
	for _, acc := range order {
		res.Authors = append(res.Authors, acc.finish())
	}
	slices.SortStableFunc(res.Authors, func(a, b AuthorActivity) int {
		return cmp.Or(b.Commits-a.Commits, b.LastAt.Compare(a.LastAt))
	})
	return res, nil
}

// areaNames maps project and component ids to slugs and paths.
func (s *Service) areaNames(ctx context.Context) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	projects, err := s.st.Projects(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		var a domain.ProjectAttrs
		_ = json.Unmarshal(p.Attrs, &a)
		out[p.ID] = a.Slug
	}
	comps, err := s.st.Components(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range comps {
		var a domain.ComponentAttrs
		_ = json.Unmarshal(c.Attrs, &a)
		out[c.ID] = strings.Trim(a.Path, "/")
	}
	return out, nil
}

// touches reports whether any file is rel or lies below it.
func touches(files []string, rel string) bool {
	rel = strings.Trim(rel, "/")
	for _, f := range files {
		if f == rel || strings.HasPrefix(f, rel+"/") {
			return true
		}
	}
	return false
}

// containerDirs hold one module per subdirectory, so the area is two levels deep.
var containerDirs = []string{"src", "services", "apps", "packages", "cmd", "internal", "lib", "app", "modules", "pkg"}

// areasOf names the parts of a repository a commit touched: its component,
// or the top-level directories of its files ("src/be" under container dirs).
func areasOf(componentID *uuid.UUID, files []string, names map[uuid.UUID]string) []string {
	if componentID != nil {
		if n := names[*componentID]; n != "" {
			return []string{n}
		}
	}
	var out []string
	for _, f := range files {
		parts := strings.Split(strings.Trim(f, "/"), "/")
		area := "(root)"
		switch {
		case len(parts) >= 3 && slices.Contains(containerDirs, parts[0]):
			area = parts[0] + "/" + parts[1]
		case len(parts) >= 2:
			area = parts[0]
		}
		if !slices.Contains(out, area) {
			out = append(out, area)
		}
	}
	return out
}

type authorAcc struct {
	AuthorActivity
	areas map[string]int
}

func (acc *authorAcc) add(r store.RecentCommit, a domain.CommitAttrs, names map[uuid.UUID]string, recent int, multiProject bool) {
	acc.Commits++
	project := ""
	if r.ProjectID != nil {
		project = names[*r.ProjectID]
	}
	if multiProject && project != "" && !slices.Contains(acc.Projects, project) {
		acc.Projects = append(acc.Projects, project)
	}
	for _, area := range areasOf(r.ComponentID, a.Files, names) {
		acc.areas[area]++
	}
	for _, k := range a.TicketKeys {
		if len(acc.Tickets) < maxActivityTickets && !slices.Contains(acc.Tickets, k) {
			acc.Tickets = append(acc.Tickets, k)
		}
	}
	if b := a.Branch; b != "" && len(acc.Branches) < maxActivityBranches && !slices.Contains(acc.Branches, b) {
		acc.Branches = append(acc.Branches, b)
	}
	if len(acc.Recent) < recent {
		brief := CommitBrief{ID: r.ID, Hash: a.Hash[:min(len(a.Hash), 12)], Subject: r.Title, At: r.At, Branch: a.Branch}
		if multiProject {
			brief.Project = project
		}
		acc.Recent = append(acc.Recent, brief)
	}
}

func (acc *authorAcc) finish() AuthorActivity {
	out := acc.AuthorActivity
	out.Areas = make([]AreaCount, 0, len(acc.areas))
	for area, n := range acc.areas {
		out.Areas = append(out.Areas, AreaCount{Area: area, Commits: n})
	}
	slices.SortFunc(out.Areas, func(a, b AreaCount) int { return cmp.Or(b.Commits-a.Commits, strings.Compare(a.Area, b.Area)) })
	if len(out.Areas) > maxActivityAreas {
		out.Areas = out.Areas[:maxActivityAreas]
	}
	if out.Recent == nil {
		out.Recent = []CommitBrief{}
	}
	return out
}

// activityLines renders the digest for a context bundle: one line per
// author, L0 without the latest commit, L1 with it.
func activityLines(r ActivityResult) (l0, l1 []string) {
	for i, a := range r.Authors {
		if i == contextActivityAuthors {
			break
		}
		line := fmt.Sprintf("- %s — %d commit(s), last %s", a.Author, a.Commits, a.LastAt.Format(time.DateOnly))
		if len(a.Areas) > 0 {
			parts := make([]string, 0, 3)
			for _, ar := range a.Areas[:min(3, len(a.Areas))] {
				parts = append(parts, fmt.Sprintf("%s (%d)", ar.Area, ar.Commits))
			}
			line += "; areas: " + strings.Join(parts, ", ")
		}
		if len(a.Tickets) > 0 {
			line += "; tickets: " + strings.Join(a.Tickets[:min(4, len(a.Tickets))], ", ")
		}
		full := line
		if len(a.Recent) > 0 {
			full += "; latest: " + oneLine(a.Recent[0].Subject, 100)
		}
		l0, l1 = append(l0, line), append(l1, full)
	}
	return l0, l1
}
