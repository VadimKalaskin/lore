// Package domain holds node and edge types, attribute validation and the
// convention-resolution rules. It has no I/O.
package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Kind is a node type.
type Kind string

// Node kinds.
const (
	KindProject    Kind = "project"
	KindComponent  Kind = "component"
	KindDecision   Kind = "decision"
	KindConvention Kind = "convention"
	KindPlan       Kind = "plan"
	KindChange     Kind = "change"
	KindCommitment Kind = "commitment"
	KindNote       Kind = "note"
	KindTerm       Kind = "term"
	KindTicket     Kind = "ticket"
	KindCommit     Kind = "commit"
	KindSource     Kind = "source"
)

// Kinds lists every node kind in display order.
var Kinds = []Kind{
	KindProject, KindComponent, KindDecision, KindConvention, KindPlan, KindCommitment, KindChange,
	KindNote, KindTerm, KindTicket, KindCommit, KindSource,
}

// ParseKind validates a kind name.
func ParseKind(s string) (Kind, error) {
	k := Kind(s)
	if slices.Contains(Kinds, k) {
		return k, nil
	}
	return "", fmt.Errorf("unknown kind %q; valid kinds: %s", s, joinKinds(Kinds))
}

// IsServiceKind reports kinds that are created only by the system and cannot
// be written through lore_remember/lore_propose.
func (k Kind) IsServiceKind() bool {
	switch k {
	case KindCommit, KindTicket, KindSource, KindProject:
		return true
	}
	return false
}

// WritableKinds are the kinds agents may create.
func WritableKinds() []Kind {
	var out []Kind
	for _, k := range Kinds {
		if !k.IsServiceKind() {
			out = append(out, k)
		}
	}
	return out
}

func joinKinds(ks []Kind) string {
	s := make([]string, len(ks))
	for i, k := range ks {
		s[i] = string(k)
	}
	return strings.Join(s, ", ")
}

// Status is a node lifecycle state.
type Status string

// Node statuses.
const (
	StatusDraft      Status = "draft"
	StatusActive     Status = "active"
	StatusSuperseded Status = "superseded"
	StatusArchived   Status = "archived"
	StatusRejected   Status = "rejected"
)

// InactiveVisible are the non-active statuses returned by include_inactive.
// Drafts and rejected drafts live in the review queue, not in search.
var InactiveVisible = []Status{StatusSuperseded, StatusArchived}

// EdgeType is a directed relation.
type EdgeType string

// Edge types.
const (
	EdgeBelongsTo   EdgeType = "belongs_to" // virtual, never stored
	EdgeSupersedes  EdgeType = "supersedes"
	EdgeRelatesTo   EdgeType = "relates_to"
	EdgeDependsOn   EdgeType = "depends_on"
	EdgeImplements  EdgeType = "implements"
	EdgeAffects     EdgeType = "affects"
	EdgeDerivedFrom EdgeType = "derived_from"
	EdgeContradicts EdgeType = "contradicts"
)

// EdgeTypes lists every edge type, including the virtual belongs_to.
var EdgeTypes = []EdgeType{
	EdgeBelongsTo, EdgeSupersedes, EdgeRelatesTo, EdgeDependsOn, EdgeImplements,
	EdgeAffects, EdgeDerivedFrom, EdgeContradicts,
}

// ParseEdgeType validates an edge type name.
func ParseEdgeType(s string) (EdgeType, error) {
	t := EdgeType(s)
	if slices.Contains(EdgeTypes, t) {
		return t, nil
	}
	names := make([]string, len(EdgeTypes))
	for i, e := range EdgeTypes {
		names[i] = string(e)
	}
	return "", fmt.Errorf("unknown edge type %q; valid types: %s", s, strings.Join(names, ", "))
}

// ValidateLink checks that an explicit (stored) edge is allowed between two
// node kinds. belongs_to and supersedes cannot be created as plain links:
// the first is derived from project/component, the second has its own
// transactional operation.
func ValidateLink(t EdgeType, from, to Kind) error {
	oneOf := func(k Kind, allowed ...Kind) bool { return slices.Contains(allowed, k) }
	switch t {
	case EdgeBelongsTo:
		return fmt.Errorf("belongs_to is derived from project/component and cannot be linked explicitly; set project instead")
	case EdgeSupersedes:
		return fmt.Errorf("supersedes cannot be linked explicitly; use lore_supersede")
	case EdgeRelatesTo, EdgeContradicts:
		return nil
	case EdgeDependsOn:
		structural := oneOf(from, KindProject, KindComponent) && oneOf(to, KindProject, KindComponent)
		plans := from == KindPlan && to == KindPlan
		if structural || plans {
			return nil
		}
		return fmt.Errorf("depends_on links project/component -> project/component or plan -> plan, got %s -> %s", from, to)
	case EdgeImplements:
		if oneOf(from, KindCommit, KindChange) && oneOf(to, KindTicket, KindPlan, KindDecision) {
			return nil
		}
		return fmt.Errorf("implements links commit/change -> ticket/plan/decision, got %s -> %s", from, to)
	case EdgeAffects:
		if oneOf(from, KindDecision, KindChange) && oneOf(to, KindProject, KindComponent) {
			return nil
		}
		return fmt.Errorf("affects links decision/change -> project/component, got %s -> %s", from, to)
	case EdgeDerivedFrom:
		if to == KindSource {
			return nil
		}
		return fmt.Errorf("derived_from must point to a source node, got %s -> %s", from, to)
	}
	return fmt.Errorf("unknown edge type %q", t)
}
