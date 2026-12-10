package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
	"github.com/VadimKalaskin/lore/internal/store"
)

const scanActor = "ingest:scan"

// ScanChange describes what a scan did to one project or component.
type ScanChange struct {
	Kind   domain.Kind `json:"kind"`
	Name   string      `json:"name"`
	Action string      `json:"action"` // created, updated, unchanged
}

// ApplyScan upserts discovered repos as project and component nodes.
// Projects that were not found are left untouched (a repo may be moved or
// temporarily absent); deleting knowledge is a human decision.
func (s *Service) ApplyScan(ctx context.Context, repos []projects.Repo) ([]ScanChange, error) {
	var out []ScanChange
	for _, r := range repos {
		attrs, err := json.Marshal(domain.ProjectAttrs{
			Slug: r.Slug, Paths: r.Paths, GitRemote: r.GitRemote, Stack: r.Stack, DefaultBranch: r.DefaultBranch,
		})
		if err != nil {
			return nil, fmt.Errorf("encode project attrs: %w", err)
		}
		proj, action, err := s.upsert(ctx, domain.KindProject, r.Slug, nil, attrs, func() (domain.Node, error) {
			return s.st.ProjectBySlug(ctx, r.Slug)
		})
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", r.Slug, err)
		}
		out = append(out, ScanChange{Kind: domain.KindProject, Name: r.Slug, Action: action})

		for _, c := range r.Components {
			cattrs, err := json.Marshal(domain.ComponentAttrs{Path: c.Path, Stack: c.Stack})
			if err != nil {
				return nil, fmt.Errorf("encode component attrs: %w", err)
			}
			pid := proj.ID
			_, action, err := s.upsert(ctx, domain.KindComponent, c.Path, &pid, cattrs, func() (domain.Node, error) {
				return s.st.ComponentByPath(ctx, pid, c.Path)
			})
			if err != nil {
				return nil, fmt.Errorf("component %s/%s: %w", r.Slug, c.Path, err)
			}
			out = append(out, ScanChange{Kind: domain.KindComponent, Name: r.Slug + "/" + c.Path, Action: action})
		}
	}
	return out, nil
}

func (s *Service) upsert(ctx context.Context, kind domain.Kind, title string, projectID *uuid.UUID, attrs json.RawMessage,
	find func() (domain.Node, error)) (domain.Node, string, error) {
	attrs, err := domain.NormalizeAttrs(kind, title, attrs)
	if err != nil {
		return domain.Node{}, "", err
	}
	cur, err := find()
	switch {
	case errors.Is(err, store.ErrNotFound):
		n, err := s.st.CreateNode(ctx, store.NewNode{
			Kind: kind, Title: title, ProjectID: projectID, Attrs: attrs, CreatedBy: scanActor, Reason: "projects scan",
		})
		return n, "created", err
	case err != nil:
		return domain.Node{}, "", err
	}
	if jsonEqual(cur.Attrs, attrs) && cur.Title == title {
		return cur, "unchanged", nil
	}
	n, err := s.st.UpdateNode(ctx, cur.ID, func(n domain.Node) (domain.Node, error) {
		n.Title, n.Attrs = title, attrs
		return n, nil
	}, "projects scan", scanActor)
	return n, "updated", err
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return slices.Equal(xb, yb)
}
