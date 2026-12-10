package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Node is a knowledge-graph node without its embedding and tsv.
type Node struct {
	ID              uuid.UUID       `json:"id"`
	Kind            Kind            `json:"kind"`
	Title           string          `json:"title"`
	Summary         string          `json:"summary"`
	Body            string          `json:"body"`
	Status          Status          `json:"status"`
	ProjectID       *uuid.UUID      `json:"project_id"`
	ComponentID     *uuid.UUID      `json:"component_id"`
	Tags            []string        `json:"tags"`
	Attrs           json.RawMessage `json:"attrs"`
	Confidence      *float32        `json:"confidence,omitempty"`
	Evidence        string          `json:"evidence,omitempty"`
	UpdateOf        *uuid.UUID      `json:"update_of,omitempty"`
	CreatedBy       string          `json:"created_by"`
	Version         int             `json:"version"`
	ValidFrom       time.Time       `json:"valid_from"`
	ValidTo         *time.Time      `json:"valid_to"`
	EmbeddingStatus string          `json:"embedding_status"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// Edge is a directed relation. Virtual belongs_to edges have no ID.
type Edge struct {
	ID        uuid.UUID       `json:"id,omitzero"`
	Type      EdgeType        `json:"type"`
	FromID    uuid.UUID       `json:"from_id"`
	ToID      uuid.UUID       `json:"to_id"`
	Attrs     json.RawMessage `json:"attrs,omitempty"`
	CreatedBy string          `json:"created_by,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// Version is one append-only history entry of a node.
type Version struct {
	Version   int             `json:"version"`
	Snapshot  json.RawMessage `json:"snapshot"`
	Reason    string          `json:"reason"`
	ChangedBy string          `json:"changed_by"`
	CreatedAt time.Time       `json:"created_at"`
}

// Link is an outgoing edge requested together with a write.
type Link struct {
	Type EdgeType  `json:"type"`
	ToID uuid.UUID `json:"to_id"`
}

// EstimateTokens approximates the token count of s as runes/3, which is
// conservative for mixed Russian/English text.
func EstimateTokens(s string) int {
	n := 0
	for range s {
		n++
	}
	return (n + 2) / 3
}
