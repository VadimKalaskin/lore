package mcpserver

import (
	"context"

	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ResolveIn struct {
	Reference string `json:"reference" jsonschema:"Project slug, absolute path or Git remote"`
}
type ResumeIn struct {
	Project   string `json:"project" jsonschema:"Project slug or registered path"`
	Task      int    `json:"task,omitempty"`
	Completed bool   `json:"include_completed,omitempty"`
}

func (h *handlers) addWorkTools(s *mcp.Server) {
	addTool(s, &mcp.Tool{Name: "lore_resolve", Description: "Find registered projects by slug, path or Git remote. Confirm ambiguous matches before writing.", Annotations: readOnly("Resolve project")}, func(ctx context.Context, _ *mcp.CallToolRequest, in ResolveIn) (*mcp.CallToolResult, service.Resolution, error) {
		r, err := h.svc.ResolveReference(ctx, in.Reference)
		return nil, r, err
	})
	addTool(s, &mcp.Tool{Name: "lore_resume", Description: "Read active handoffs and known problems for one project. Includes checkpoint versions and truncated previews. Fetch the full node before updating.", Annotations: readOnly("Resume work")}, func(ctx context.Context, _ *mcp.CallToolRequest, in ResumeIn) (*mcp.CallToolResult, service.WorkList, error) {
		result, err := h.svc.Resume(ctx, in.Project, in.Task, in.Completed)
		return nil, result, err
	})
	addTool(s, &mcp.Tool{Name: "lore_checkpoint", Description: "Save scoped progress or outcome. Use open before changes, blocked or issue for unresolved work, done after verification. Reuse id and version. Returns concurrent file conflicts; coordinate before editing. Never store secrets or raw conversations.", Annotations: &mcp.ToolAnnotations{Title: "Save handoff", OpenWorldHint: new(false)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in service.WorkInput) (*mcp.CallToolResult, service.WorkResult, error) {
		result, err := h.svc.Checkpoint(ctx, in)
		return nil, result, err
	})
	addTool(s, &mcp.Tool{Name: "lore_lessons", Description: "Find solutions and known issues scoped to one project plus human-approved anonymized global knowledge. Optionally propose a sanitized reusable lesson for review.", Annotations: &mcp.ToolAnnotations{Title: "Project experience", OpenWorldHint: new(false)}}, func(ctx context.Context, _ *mcp.CallToolRequest, in service.LessonInput) (*mcp.CallToolResult, service.LessonResult, error) {
		result, err := h.svc.Lessons(ctx, in)
		return nil, result, err
	})
}
