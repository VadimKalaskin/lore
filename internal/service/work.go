package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/google/uuid"
)

type Resolution struct {
	Projects []string `json:"projects"`
	Project  string   `json:"project,omitempty"`
	Warning  string   `json:"warning,omitempty"`
}

func remoteKey(ref string) string {
	if !strings.Contains(ref, "://") {
		if host, path, ok := strings.Cut(ref, ":"); ok && !strings.Contains(host, "/") {
			ref = "ssh://" + host + "/" + path
		}
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" || u.Path == "" {
		return ""
	}
	return strings.ToLower(u.Host) + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
}

// ResolveReference never echoes remote credentials or chooses between tied roots.
func (s *Service) ResolveReference(ctx context.Context, ref string) (Resolution, error) {
	r := Resolution{Projects: []string{}}
	ref = strings.TrimSpace(ref)
	projects, err := s.st.Projects(ctx)
	if err != nil {
		return r, err
	}
	path := ""
	if IsPathRef(ref) {
		path, err = normalizePath(ref)
		if err != nil {
			return r, err
		}
	}
	key := remoteKey(ref)
	longest := 0
	for _, p := range projects {
		var a domain.ProjectAttrs
		if json.Unmarshal(p.Attrs, &a) != nil || a.Slug == "" {
			continue
		}
		if ref == a.Slug || key != "" && key == remoteKey(a.GitRemote) {
			r.Projects = append(r.Projects, a.Slug)
		}
		if path == "" {
			continue
		}
		for _, root := range a.Paths {
			root, e := normalizePath(root)
			if e != nil || !hasPathPrefix(path, root) || len(root) < longest {
				continue
			}
			if len(root) > longest {
				r.Projects = nil
				longest = len(root)
			}
			r.Projects = append(r.Projects, a.Slug)
		}
	}
	slices.Sort(r.Projects)
	r.Projects = slices.Compact(r.Projects)
	switch len(r.Projects) {
	case 0:
		r.Warning = "No registered project matches"
	case 1:
		r.Project = r.Projects[0]
	default:
		r.Warning = "Multiple matches. Choose a project slug before writing."
	}
	return r, nil
}

type WorkInput struct {
	Project  string   `json:"project" jsonschema:"Exact project slug returned by lore_resolve"`
	Agent    string   `json:"agent" jsonschema:"Stable short identifier for this agent session"`
	Task     int      `json:"task,omitempty" jsonschema:"External task ID if applicable"`
	State    string   `json:"state" jsonschema:"open, blocked, issue or done"`
	Goal     string   `json:"goal" jsonschema:"Short work title"`
	Progress string   `json:"progress" jsonschema:"Verified findings, actions and outcome"`
	Checks   string   `json:"checks,omitempty" jsonschema:"Tests and actual results or limitations"`
	Next     string   `json:"next,omitempty" jsonschema:"Next action or unresolved question"`
	Lesson   string   `json:"lesson,omitempty" jsonschema:"Cause, unsuccessful attempts and solution, no secrets"`
	Files    []string `json:"files,omitempty" jsonschema:"Project-relative file paths currently touched"`
	Commits  []string `json:"commits,omitempty" jsonschema:"Git commit hashes"`
	ID       string   `json:"id,omitempty" jsonschema:"To continue an existing checkpoint, provide its ID and version"`
	Version  int      `json:"version,omitempty"`
}
type WorkResult struct {
	ID        string   `json:"id"`
	Version   int      `json:"version"`
	Conflicts []string `json:"conflicts"`
}

var agentPattern = regexp.MustCompile(`^[\pL0-9._-]{1,70}$`)
var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func (s *Service) Checkpoint(ctx context.Context, in WorkInput) (WorkResult, error) {
	result := WorkResult{Conflicts: []string{}}
	s.workMu.Lock()
	defer s.workMu.Unlock()
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil || sc.Project == nil || sc.Slug() != in.Project {
		return result, invalid("exact project required")
	}
	if !agentPattern.MatchString(in.Agent) || !slices.Contains([]string{"open", "blocked", "issue", "done"}, in.State) || strings.TrimSpace(in.Progress) == "" || strings.TrimSpace(in.Goal) == "" || len([]rune(in.Goal)) > 104 || strings.ContainsAny(in.Goal, "\r\n") || in.Task < 0 {
		return result, invalid("invalid agent, state, task, goal or progress")
	}
	if len(in.Files) > 60 || len(in.Commits) > 24 {
		return result, invalid("too many files or commits")
	}
	raw, _ := json.Marshal(in)
	if len(raw) > 20000 {
		return result, invalid("checkpoint exceeds 20 KB")
	}
	guard := redact.New()
	for _, text := range append([]string{in.Agent, in.Goal, in.Progress, in.Next, in.Checks, in.Lesson}, in.Files...) {
		if _, hits := guard.Text(text); hits > 0 || strings.ContainsRune(text, 0) {
			return result, invalid("remove sensitive data or invalid characters")
		}
	}
	tags := []string{"checkpoint", "work:" + in.State, "agent:" + in.Agent}
	links := []LinkInput{}
	if in.Task > 0 {
		tags = append(tags, fmt.Sprintf("task:%d", in.Task))
	}
	fileTags := []string{}
	for i, f := range in.Files {
		f = filepath.Clean(strings.ReplaceAll(f, "\\", "/"))
		if !filepath.IsLocal(f) || f == "." || strings.ContainsAny(f, "\r\n") || len(f) > 400 || strings.HasPrefix(filepath.Base(f), ".env") {
			return result, invalid("use project-relative paths and omit secrets")
		}
		in.Files[i] = f
		fileTags = append(fileTags, "file:"+strings.ToLower(strings.TrimSpace(f)))
	}
	for _, sha := range in.Commits {
		if !commitPattern.MatchString(sha) {
			return result, invalid("use git hashes")
		}
		rows, e := s.st.Pool().Query(ctx, `SELECT id::text FROM nodes WHERE project_id=$1 AND kind='commit' AND status='active' AND attrs->>'hash' LIKE $2 LIMIT 2`, sc.Project.ID, sha+"%")
		if e != nil {
			return result, e
		}
		var ids []string
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return result, e
			}
			ids = append(ids, id)
		}
		if rows.Err() != nil {
			return result, rows.Err()
		}
		if len(ids) == 1 {
			links = append(links, LinkInput{"relates_to", ids[0]})
		}
	}
	tags = append(tags, fileTags...)
	rows, e := s.st.Pool().Query(ctx, `SELECT id::text,unnest(tags) FROM nodes WHERE project_id=$1 AND status='active' AND 'checkpoint'=ANY(tags) AND tags && ARRAY['work:open','work:blocked'] AND tags && $2::text[] AND id::text<>$3 AND updated_at>now()-interval '24 hours'`, sc.Project.ID, fileTags, in.ID)
	if e != nil {
		return result, e
	}
	for rows.Next() {
		var id, tag string
		if e = rows.Scan(&id, &tag); e != nil {
			rows.Close()
			return result, e
		}
		if slices.Contains(fileTags, tag) {
			result.Conflicts = append(result.Conflicts, tag[5:]+" · "+id)
		}
	}
	if rows.Err() != nil {
		return result, rows.Err()
	}
	title := "Work · " + in.Goal
	summary := string([]rune(in.Progress)[:min(118, len([]rune(in.Progress)))])
	summary = strings.Join(strings.Fields(summary), " ")
	body := "Agent " + in.Agent + " · " + in.State
	if in.Task > 0 {
		body += fmt.Sprintf(" · task #%d", in.Task)
	}
	for _, x := range [][2]string{{"Progress", in.Progress}, {"Checks", in.Checks}, {"Next", in.Next}, {"Lesson", in.Lesson}, {"Files", strings.Join(in.Files, ", ")}, {"Git", strings.Join(in.Commits, ", ")}} {
		if x[1] != "" {
			body += "\n\n**" + x[0] + "**\n" + x[1]
		}
	}
	typ := "fact"
	if in.Lesson != "" {
		typ = "howto"
	}
	if in.State == "issue" || in.State == "blocked" {
		typ = "gotcha"
	}
	attrs, _ := json.Marshal(domain.NoteAttrs{NoteType: typ})
	actor := Actor("work:" + in.Agent)
	if in.ID == "" {
		if in.Version != 0 {
			return result, invalid("checkpoint id required")
		}
		w, err := s.Remember(ctx, WriteInput{Project: sc.Slug(), Kind: "note", Title: title, Summary: summary, Body: body, Tags: tags, Attrs: attrs, Links: links, Force: true}, actor)
		if err != nil {
			return result, err
		}
		result.ID, result.Version = w.ID.String(), 1
	} else {
		id, err := uuid.Parse(in.ID)
		if err != nil || in.Version < 1 {
			return result, invalid("checkpoint id and version required")
		}
		cur, err := s.st.GetNode(ctx, id)
		if err != nil || cur.Status != domain.StatusActive || cur.ProjectID == nil || *cur.ProjectID != sc.Project.ID || !strings.HasPrefix(cur.CreatedBy, "work:") || !slices.Contains(cur.Tags, "checkpoint") {
			return result, invalid("unknown checkpoint for this project")
		}
		for _, tag := range cur.Tags {
			if strings.HasPrefix(tag, "task:") && !slices.Contains(tags, tag) {
				return result, invalid("cannot move a checkpoint between tasks")
			}
		}
		edges := []domain.Link{}
		for _, l := range links {
			to, err := uuid.Parse(l.ToID)
			if err != nil {
				return result, err
			}
			edges = append(edges, domain.Link{Type: "relates_to", ToID: to})
		}
		n, err := s.updateWithLinks(ctx, id, Patch{Title: &title, Summary: &summary, Body: &body, Tags: &tags, Attrs: attrs}, "work "+in.State, in.Version, actor, edges)
		if err != nil {
			return result, err
		}
		result.ID, result.Version = n.ID.String(), n.Version

	}
	return result, nil
}

type WorkItem struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Version int    `json:"version"`
	Body    string `json:"body"`
	Updated string `json:"updated"`
	Stale   bool   `json:"stale"`
}
type WorkList struct {
	Items []WorkItem `json:"items"`
}

func (s *Service) Resume(ctx context.Context, ref string, task int, all bool) (WorkList, error) {
	out := WorkList{Items: []WorkItem{}}
	sc, err := s.ResolveScope(ctx, ref)
	if err != nil || sc.Project == nil || task < 0 {
		return out, invalid("exact project required")
	}
	rows, err := s.st.Pool().Query(ctx, `SELECT id::text,title,version,left(body,2400),updated_at,
 ('work:open'=ANY(tags) AND updated_at<now()-interval '1 day') OR ('work:blocked'=ANY(tags) AND updated_at<now()-interval '7 days') OR ('work:issue'=ANY(tags) AND updated_at<now()-interval '30 days')
 FROM nodes WHERE project_id=$1 AND status='active' AND 'checkpoint'=ANY(tags) AND ($2 OR NOT 'work:done'=ANY(tags)) AND ( $3::bigint=0 OR 'task:'||$3::text=ANY(tags))
 ORDER BY ('work:done'=ANY(tags)),updated_at DESC LIMIT 20`, sc.Project.ID, all, task)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v WorkItem
		var t time.Time
		if err := rows.Scan(&v.ID, &v.Title, &v.Version, &v.Body, &t, &v.Stale); err != nil {
			return out, err
		}
		v.Project = sc.Slug()
		v.Updated = t.UTC().Format(time.RFC3339)
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}

type LessonInput struct {
	Project  string `json:"project" jsonschema:"Project slug or registered path"`
	Query    string `json:"query" jsonschema:"Technical symptom or title"`
	Proposal string `json:"proposal,omitempty" jsonschema:"Only when asked to share a lesson, supply a generic description free of personal and site information. Creates a draft for human review."`
}
type LessonResult struct {
	Matches []WorkItem `json:"matches"`
	Draft   string     `json:"draft,omitempty"`
}

var identifying = regexp.MustCompile(`(?i)(://|@|[a-z0-9-]+\.(?:ru|com|net|org|io|рф)\b|\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b|/(?:var|home|root|srv)/|\+?\d[\d ()-]{8,}\d)`)

func (s *Service) Lessons(ctx context.Context, in LessonInput) (LessonResult, error) {
	out := LessonResult{Matches: []WorkItem{}}
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil || sc.Project == nil || strings.TrimSpace(in.Query) == "" || len(in.Query) > 2000 {
		return out, invalid("provide a project and query")
	}
	if in.Proposal != "" {
		text := in.Query + " " + in.Proposal
		if _, hits := redact.New().Text(text); hits > 0 || identifying.MatchString(text) || strings.Contains(strings.ToLower(text), strings.ToLower(sc.Slug())) || len(text) > 6000 {
			return out, invalid("remove identifiers and secrets before proposing shared knowledge")
		}
		draft, err := s.Propose(ctx, WriteInput{Kind: "note", Title: in.Query, Body: in.Proposal, Attrs: json.RawMessage(`{"note_type":"howto"}`), Tags: []string{"shared-lesson"}, Evidence: in.Proposal, Force: true}, Actor("work:shared-review"))
		if err != nil {
			return out, err
		}
		out.Draft = draft.ID.String()
	}
	rows, err := s.st.Pool().Query(ctx, `WITH terms AS (SELECT plainto_tsquery('russian',$2) || plainto_tsquery('english',$2) AS q)
 SELECT n.id::text, n.title, n.version,left(n.body,1600),n.updated_at,coalesce(p.attrs->>'slug','shared'),
 ('work:issue'=ANY(n.tags) AND n.updated_at < now()-interval '30 days')
 FROM nodes n CROSS JOIN terms LEFT JOIN nodes p ON p.id=n.project_id
 WHERE n.status='active' AND ((n.project_id=$1 AND (n.kind IN ('decision','change') OR n.attrs->>'note_type' IN ('howto','gotcha') OR 'checkpoint'=ANY(n.tags))) OR
 (n.project_id IS NULL AND 'shared-lesson'=ANY(n.tags) AND n.created_by='work:shared-review' AND EXISTS (SELECT 1 FROM node_versions v WHERE v.node_id=n.id AND v.version=n.version AND v.snapshot->>'status'='active' AND v.changed_by='user')))
 AND (n.tsv @@ terms.q OR word_similarity(lower($2),lower(n.title||' '||n.body))>0.42)
 ORDER BY ts_rank_cd(n.tsv,terms.q) DESC, word_similarity(lower($2),lower(n.title||' '||n.body)) DESC,n.updated_at DESC LIMIT 10`, sc.Project.ID, in.Query)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v WorkItem
		var t time.Time
		if err := rows.Scan(&v.ID, &v.Title, &v.Version, &v.Body, &t, &v.Project, &v.Stale); err != nil {
			return out, err
		}
		v.Updated = t.UTC().Format(time.RFC3339)
		out.Matches = append(out.Matches, v)
	}
	return out, rows.Err()
}
