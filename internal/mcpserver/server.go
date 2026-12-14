// Package mcpserver exposes the service as MCP tools (contract: docs/api.md
// and the README tool table). It is a thin translation layer: validation and business rules live
// in internal/service.
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
	"github.com/VadimKalaskin/lore/internal/service"
)

const instructions = `Lore: curated decisions, conventions, plans and changes across all of the user's repositories.
Call lore_context at the start of non-trivial work (project = your cwd). Use lore_search before architectural choices.
Save explicit decisions and rules with lore_remember; use lore_propose when unsure. Never store secrets.`

// New builds the MCP server with all tools and the conventions resource.
func New(svc *service.Service, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "lore", Title: "Lore", Version: version},
		&mcp.ServerOptions{Instructions: instructions})
	h := &handlers{svc: svc}

	addTool(s, &mcp.Tool{
		Name:        "lore_context",
		Description: "Compact markdown bundle for a project: project summary, conventions in effect (must first), decisions relevant to the task, active plans, changes of the last 14 days, my commitments that are overdue or due within 3 days, and warnings. Call it before non-trivial work. Items are one-line summaries or key fields (detail); every item carries an id for lore_get, which returns the full node.",
		Annotations: readOnly("Project context"),
	}, h.context)
	addTool(s, &mcp.Tool{
		Name:        "lore_conventions",
		Description: "Conventions in effect for a project, component or file path, resolved global → project → component → path globs (more specific overrides less specific with the same category and key). Each item shows the level it comes from.",
		Annotations: readOnly("Resolved conventions"),
	}, h.conventions)
	addTool(s, &mcp.Tool{
		Name:        "lore_search",
		Description: "Search knowledge across all projects (Russian and English). project boosts that project's nodes. Only active nodes unless include_inactive. degraded=true means full-text only (no vector search).",
		Annotations: readOnly("Search knowledge"),
	}, h.search)
	addTool(s, &mcp.Tool{
		Name:        "lore_get",
		Description: "Fetch one node with its edges (including the virtual belongs_to) and optionally its version history.",
		Annotations: readOnly("Get node"),
	}, h.get)
	addTool(s, &mcp.Tool{
		Name:        "lore_neighbors",
		Description: "Subgraph around a node: nodes and edges up to depth hops (max 3), optionally filtered by edge types.",
		Annotations: readOnly("Graph neighbours"),
	}, h.neighbors)
	addTool(s, &mcp.Tool{
		Name:        "lore_remember",
		Description: "Store knowledge as active right away: kind decision|convention|plan|commitment|change|note|term. Use it when the user made a decision or stated a rule; use kind=commitment for a promise the user made (direction i_owe) or was given (owed_to_me). Returns {id, status} or {duplicate_candidates} when a similar node exists (then pass update_of to update it, or force to create anyway). For contract changes between projects use kind=change with an affects link to each dependent project.",
		Annotations: &mcp.ToolAnnotations{Title: "Remember", DestructiveHint: new(false), IdempotentHint: false, OpenWorldHint: new(false)},
	}, h.remember)
	addTool(s, &mcp.Tool{
		Name:        "lore_propose",
		Description: "Like lore_remember, but creates a draft for the human review queue. Use it when you are not sure the user meant a lasting decision or rule. evidence must quote the words that justify it.",
		Annotations: &mcp.ToolAnnotations{Title: "Propose", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, h.propose)
	addTool(s, &mcp.Tool{
		Name:        "lore_commitments",
		Description: "The user's commitments (promises): what they promised to whom (direction i_owe) and what others promised them (owed_to_me), with due dates. Use it to answer \"what did I promise and to whom\". Defaults to open commitments, overdue first. Mark one done with lore_update attrs {commitment_status: done}.",
		Annotations: readOnly("Commitments"),
	}, h.commitments)
	addTool(s, &mcp.Tool{
		Name:        "lore_activity",
		Description: "Who on the team committed what and where lately, from the git history of registered repositories: commits grouped by author with the areas (components or top-level directories) they touched, ticket keys, branches and their latest commits. Use it before changing an area to see who else works there and what changed, or to answer \"who did X\" and \"what happened in this project this week\". project = slug or your cwd (a cwd inside a component narrows to it); path narrows to a file or directory.",
		Annotations: readOnly("Team activity"),
	}, h.activity)
	addTool(s, &mcp.Tool{
		Name:        "lore_update",
		Description: "Patch a node (title, summary, body, tags, attrs merged by key with null deleting a key, status active|archived) and record a new version with a reason. To replace a decision or rule that is no longer true, use lore_supersede instead.",
		Annotations: &mcp.ToolAnnotations{Title: "Update", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, h.update)
	addTool(s, &mcp.Tool{
		Name:        "lore_supersede",
		Description: "Replace an active node with a new one: the old node becomes superseded (kept in history, never shown as current) and the new one gets a supersedes edge to it. new.kind and new.project default to the old node's.",
		Annotations: &mcp.ToolAnnotations{Title: "Supersede", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, h.supersede)

	s.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "project-conventions",
		Title:       "Project conventions",
		URITemplate: "lore://project/{slug}/conventions",
		Description: "Conventions in effect at a project's root, as markdown.",
		MIMEType:    "text/markdown",
	}, h.conventionsResource)
	return s
}

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: new(false)}
}

type handlers struct {
	svc *service.Service
}

// ---- inputs ----

// ContextIn is the lore_context input.
type ContextIn struct {
	Project   string   `json:"project" jsonschema:"project slug or the absolute path of your cwd"`
	Task      string   `json:"task,omitempty" jsonschema:"what you are about to do; selects relevant decisions"`
	Paths     []string `json:"paths,omitempty" jsonschema:"files the task touches (absolute or project-relative); enables path-scoped conventions"`
	MaxTokens int      `json:"max_tokens,omitempty" jsonschema:"token budget for the bundle (default 4000)"`
	Detail    string   `json:"detail,omitempty" jsonschema:"auto (default: must-conventions and top 3 decisions with key fields, the rest as one-line summaries), l0 (one line per item) or l1 (key fields for every item); fetch full nodes with lore_get"`
}

// ConventionsIn is the lore_conventions input.
type ConventionsIn struct {
	Project  string `json:"project" jsonschema:"project slug or the absolute path of your cwd"`
	Category string `json:"category,omitempty" jsonschema:"code_style, commit_style, branching, naming, api_contract, testing, security, review, deploy, docs, tooling or other"`
	Path     string `json:"path,omitempty" jsonschema:"file path (absolute or project-relative) to match applies_to_paths globs"`
}

// SearchIn is the lore_search input.
type SearchIn struct {
	Query           string   `json:"query" jsonschema:"free text, Russian or English"`
	Project         string   `json:"project,omitempty" jsonschema:"project slug or cwd; boosts that project's nodes"`
	Kinds           []string `json:"kinds,omitempty" jsonschema:"filter by node kinds"`
	IncludeInactive bool     `json:"include_inactive,omitempty" jsonschema:"also return superseded and archived nodes"`
	Limit           int      `json:"limit,omitempty" jsonschema:"max results (default 10, max 50)"`
}

// GetIn is the lore_get input.
type GetIn struct {
	ID          string `json:"id" jsonschema:"node id"`
	WithEdges   *bool  `json:"with_edges,omitempty" jsonschema:"include edges (default true)"`
	WithHistory bool   `json:"with_history,omitempty" jsonschema:"include all versions (default false)"`
}

// NeighborsIn is the lore_neighbors input.
type NeighborsIn struct {
	ID        string   `json:"id" jsonschema:"start node id"`
	EdgeTypes []string `json:"edge_types,omitempty" jsonschema:"belongs_to, supersedes, relates_to, depends_on, implements, affects, derived_from, contradicts (default all)"`
	Depth     int      `json:"depth,omitempty" jsonschema:"hops, 1 to 3 (default 1)"`
}

// CommitmentsIn is the lore_commitments input.
type CommitmentsIn struct {
	Status       string `json:"status,omitempty" jsonschema:"open (default), done, cancelled, overdue (open and past due) or all"`
	Direction    string `json:"direction,omitempty" jsonschema:"i_owe (the user promised) or owed_to_me (promised to the user); default both"`
	DueBefore    string `json:"due_before,omitempty" jsonschema:"YYYY-MM-DD; only commitments due on or before this date"`
	Counterparty string `json:"counterparty,omitempty" jsonschema:"part of the counterparty name (case-insensitive)"`
	Project      string `json:"project,omitempty" jsonschema:"project slug or cwd; limits to that project plus global commitments (default all)"`
	Limit        int    `json:"limit,omitempty" jsonschema:"max items (default 50, max 500)"`
}

// ActivityIn is the lore_activity input.
type ActivityIn struct {
	Project string `json:"project,omitempty" jsonschema:"project slug or your cwd; omit for every project"`
	Path    string `json:"path,omitempty" jsonschema:"file or directory (absolute or project-relative); only commits touching it"`
	Days    int    `json:"days,omitempty" jsonschema:"window in days, 1 to 90 (default 7)"`
	Author  string `json:"author,omitempty" jsonschema:"part of an author name (case-insensitive)"`
	Recent  int    `json:"recent,omitempty" jsonschema:"latest commits listed per author, 0 to 20 (default 3)"`
}

// LinkIn is an outgoing edge of a write.
type LinkIn struct {
	Type string `json:"type" jsonschema:"relates_to, depends_on, implements, affects, derived_from or contradicts"`
	ToID string `json:"to_id" jsonschema:"target node id"`
}

// RememberIn is the lore_remember input.
type RememberIn struct {
	Kind     string         `json:"kind" jsonschema:"decision, convention, plan, commitment, change, note, term or component"`
	Title    string         `json:"title" jsonschema:"short title; for conventions the rule itself in imperative mood"`
	Body     string         `json:"body" jsonschema:"markdown details and rationale"`
	Summary  string         `json:"summary,omitempty" jsonschema:"one line, at most 120 characters, shown in compact context; defaults to the first sentence of body (conventions: the rule)"`
	Project  string         `json:"project,omitempty" jsonschema:"project slug or cwd; omit for global knowledge"`
	Attrs    map[string]any `json:"attrs,omitempty" jsonschema:"kind-specific attributes, e.g. convention {category, rule, rationale, enforcement: must|should, applies_to_paths, key}; decision {context, decision, alternatives:[{option, why_not}], consequences, decided_at}; change {change_type, breaking, affected}; plan {goal, steps:[{text, done}], plan_status, due}; commitment {direction: i_owe|owed_to_me, counterparty, due, commitment_status: open|done|cancelled, origin}; note {note_type}"`
	Links    []LinkIn       `json:"links,omitempty" jsonschema:"outgoing edges, e.g. {type: affects, to_id: <project id>}"`
	Force    bool           `json:"force,omitempty" jsonschema:"create even if duplicate candidates exist"`
	UpdateOf string         `json:"update_of,omitempty" jsonschema:"id of an existing node to update with this content instead of creating one"`
}

// ProposeIn is the lore_propose input.
type ProposeIn struct {
	RememberIn
	Evidence string `json:"evidence" jsonschema:"verbatim quote that justifies the proposal"`
}

// PatchIn is the lore_update patch.
type PatchIn struct {
	Title   *string        `json:"title,omitempty"`
	Summary *string        `json:"summary,omitempty" jsonschema:"one line, at most 120 characters"`
	Body    *string        `json:"body,omitempty"`
	Tags    []string       `json:"tags,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty" jsonschema:"merged into current attrs; a null value removes the key"`
	Status  *string        `json:"status,omitempty" jsonschema:"active or archived"`
}

// UpdateIn is the lore_update input.
type UpdateIn struct {
	ID     string  `json:"id" jsonschema:"node id"`
	Patch  PatchIn `json:"patch" jsonschema:"fields to change"`
	Reason string  `json:"reason" jsonschema:"why the node changes; stored in history"`
}

// NewNodeIn is the replacement node of lore_supersede.
type NewNodeIn struct {
	Kind    string         `json:"kind,omitempty" jsonschema:"defaults to the old node's kind (must match)"`
	Title   string         `json:"title"`
	Body    string         `json:"body"`
	Summary string         `json:"summary,omitempty" jsonschema:"one line, at most 120 characters; defaults to the first sentence of body"`
	Project string         `json:"project,omitempty" jsonschema:"defaults to the old node's project"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Links   []LinkIn       `json:"links,omitempty"`
}

// SupersedeIn is the lore_supersede input.
type SupersedeIn struct {
	OldID  string    `json:"old_id" jsonschema:"id of the active node being replaced"`
	New    NewNodeIn `json:"new" jsonschema:"the replacement node"`
	Reason string    `json:"reason" jsonschema:"why the old node is no longer valid"`
}

// ---- outputs ----

// ContextOut is the structured part of lore_context. It repeats the bundle
// in markdown: clients that prefer structured content over text content
// (Claude Code does) would otherwise show the agent only the metadata.
type ContextOut struct {
	Project   *string `json:"project"`
	Component *string `json:"component"`
	Tokens    int     `json:"tokens"`
	MaxTokens int     `json:"max_tokens"`
	Truncated bool    `json:"truncated"`
	Markdown  string  `json:"markdown"`
}

// UpdateOut is the lore_update output.
type UpdateOut struct {
	ID      uuid.UUID     `json:"id"`
	Version int           `json:"version"`
	Status  domain.Status `json:"status"`
}

// SupersedeOut is the lore_supersede output.
type SupersedeOut struct {
	NewID uuid.UUID `json:"new_id"`
}

// ---- handlers ----

func (h *handlers) context(ctx context.Context, _ *mcp.CallToolRequest, in ContextIn) (*mcp.CallToolResult, ContextOut, error) {
	res, err := h.svc.Context(ctx, service.ContextInput{
		Project: in.Project, Task: in.Task, Paths: in.Paths, MaxTokens: in.MaxTokens, Detail: in.Detail,
	})
	if err != nil {
		return nil, ContextOut{}, err
	}
	// The bundle goes both into text content and into structured content:
	// clients read one or the other, never reliably both.
	out := ContextOut{Project: res.Project, Component: res.Component, Tokens: res.Tokens, MaxTokens: res.MaxTokens,
		Truncated: res.Truncated, Markdown: res.Markdown}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Markdown}}}, out, nil
}

func (h *handlers) conventions(ctx context.Context, _ *mcp.CallToolRequest, in ConventionsIn) (*mcp.CallToolResult, service.ConventionsResult, error) {
	res, err := h.svc.Conventions(ctx, in.Project, in.Category, in.Path)
	return nil, res, err
}

func (h *handlers) search(ctx context.Context, _ *mcp.CallToolRequest, in SearchIn) (*mcp.CallToolResult, search.Result, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, search.Result{}, fmt.Errorf("query is required")
	}
	res, err := h.svc.Search(ctx, service.SearchInput{
		Query: in.Query, Project: in.Project, Kinds: in.Kinds, IncludeInactive: in.IncludeInactive, Limit: in.Limit,
	})
	return nil, res, err
}

func (h *handlers) get(ctx context.Context, _ *mcp.CallToolRequest, in GetIn) (*mcp.CallToolResult, service.NodeView, error) {
	id, err := parseID("id", in.ID)
	if err != nil {
		return nil, service.NodeView{}, err
	}
	withEdges := in.WithEdges == nil || *in.WithEdges
	v, err := h.svc.Get(ctx, id, withEdges, in.WithHistory)
	return nil, v, err
}

func (h *handlers) neighbors(ctx context.Context, _ *mcp.CallToolRequest, in NeighborsIn) (*mcp.CallToolResult, service.Graph, error) {
	id, err := parseID("id", in.ID)
	if err != nil {
		return nil, service.Graph{}, err
	}
	g, err := h.svc.Neighbors(ctx, id, in.EdgeTypes, in.Depth)
	return nil, g, err
}

func (h *handlers) remember(ctx context.Context, _ *mcp.CallToolRequest, in RememberIn) (*mcp.CallToolResult, service.WriteResult, error) {
	w, err := writeInput(in)
	if err != nil {
		return nil, service.WriteResult{}, err
	}
	res, err := h.svc.Remember(ctx, w, h.actor(ctx, in.Project, nil))
	return nil, res, err
}

func (h *handlers) propose(ctx context.Context, _ *mcp.CallToolRequest, in ProposeIn) (*mcp.CallToolResult, service.WriteResult, error) {
	w, err := writeInput(in.RememberIn)
	if err != nil {
		return nil, service.WriteResult{}, err
	}
	w.Evidence = in.Evidence
	res, err := h.svc.Propose(ctx, w, h.actor(ctx, in.Project, nil))
	return nil, res, err
}

func (h *handlers) commitments(ctx context.Context, _ *mcp.CallToolRequest, in CommitmentsIn) (*mcp.CallToolResult, service.CommitmentsResult, error) {
	res, err := h.svc.Commitments(ctx, service.CommitmentsInput{
		Status: in.Status, Direction: in.Direction, DueBefore: in.DueBefore, Counterparty: in.Counterparty,
		Project: in.Project, Limit: in.Limit,
	})
	return nil, res, err
}

func (h *handlers) activity(ctx context.Context, _ *mcp.CallToolRequest, in ActivityIn) (*mcp.CallToolResult, service.ActivityResult, error) {
	res, err := h.svc.Activity(ctx, service.ActivityInput{
		Project: in.Project, Path: in.Path, Days: in.Days, Author: in.Author, Recent: in.Recent,
	})
	return nil, res, err
}

func (h *handlers) update(ctx context.Context, _ *mcp.CallToolRequest, in UpdateIn) (*mcp.CallToolResult, UpdateOut, error) {
	id, err := parseID("id", in.ID)
	if err != nil {
		return nil, UpdateOut{}, err
	}
	p := service.Patch{Title: in.Patch.Title, Summary: in.Patch.Summary, Body: in.Patch.Body, Status: in.Patch.Status}
	if in.Patch.Tags != nil {
		tags := in.Patch.Tags
		p.Tags = &tags
	}
	if in.Patch.Attrs != nil {
		raw, err := json.Marshal(in.Patch.Attrs)
		if err != nil {
			return nil, UpdateOut{}, fmt.Errorf("patch.attrs: %w", err)
		}
		p.Attrs = raw
	}
	n, err := h.svc.Update(ctx, id, p, in.Reason, h.actor(ctx, "", &id))
	if err != nil {
		return nil, UpdateOut{}, err
	}
	return nil, UpdateOut{ID: n.ID, Version: n.Version, Status: n.Status}, nil
}

func (h *handlers) supersede(ctx context.Context, _ *mcp.CallToolRequest, in SupersedeIn) (*mcp.CallToolResult, SupersedeOut, error) {
	id, err := parseID("old_id", in.OldID)
	if err != nil {
		return nil, SupersedeOut{}, err
	}
	w, err := writeInput(RememberIn{Kind: in.New.Kind, Title: in.New.Title, Body: in.New.Body, Summary: in.New.Summary, Project: in.New.Project,
		Attrs: in.New.Attrs, Links: in.New.Links})
	if err != nil {
		return nil, SupersedeOut{}, err
	}
	n, err := h.svc.Supersede(ctx, id, w, in.Reason, h.actor(ctx, in.New.Project, &id))
	if err != nil {
		return nil, SupersedeOut{}, err
	}
	return nil, SupersedeOut{NewID: n.ID}, nil
}

func (h *handlers) conventionsResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	slug, ok := strings.CutPrefix(uri, "lore://project/")
	slug, ok2 := strings.CutSuffix(slug, "/conventions")
	if !ok || !ok2 || slug == "" || strings.Contains(slug, "/") {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	res, err := h.svc.Conventions(ctx, slug, "", "")
	if err != nil {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Conventions: %s\n\n", slug)
	for _, c := range res.Conventions {
		scope := string(c.Level)
		if len(c.AppliesToPaths) > 0 {
			scope = "only for " + strings.Join(c.AppliesToPaths, ", ")
		}
		fmt.Fprintf(&b, "- **%s** [%s] %s _(%s; id: %s)_\n", c.Enforcement, c.Category, c.Rule, scope, c.ID)
	}
	for _, cf := range res.Conflicts {
		fmt.Fprintf(&b, "\n> Conflict: key `%s` (%s) has %d active rules at %s level.\n", cf.Key, cf.Category, len(cf.IDs), cf.Level)
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: b.String()}}}, nil
}

// actor derives created_by for an agent from the project argument or, for
// updates, from the project of the node being changed.
func (h *handlers) actor(ctx context.Context, project string, nodeID *uuid.UUID) service.Actor {
	if project != "" {
		if sc, err := h.svc.ResolveScope(ctx, project); err == nil {
			return service.AgentActor(sc.Slug())
		}
	}
	if nodeID != nil {
		if v, err := h.svc.Get(ctx, *nodeID, false, false); err == nil && v.Project != nil {
			return service.AgentActor(*v.Project)
		}
	}
	return service.AgentActor("")
}

func writeInput(in RememberIn) (service.WriteInput, error) {
	w := service.WriteInput{
		Kind: in.Kind, Title: in.Title, Body: in.Body, Summary: in.Summary, Project: in.Project, Force: in.Force, UpdateOf: in.UpdateOf,
	}
	if in.Attrs != nil {
		raw, err := json.Marshal(in.Attrs)
		if err != nil {
			return w, fmt.Errorf("attrs: %w", err)
		}
		w.Attrs = raw
	}
	for _, l := range in.Links {
		w.Links = append(w.Links, service.LinkInput{Type: l.Type, ToID: l.ToID})
	}
	return w, nil
}

func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%s %q is not a UUID; find ids with lore_search", field, s)
	}
	return id, nil
}
