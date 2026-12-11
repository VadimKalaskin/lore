-- LLM inbox reviewer: one suggested verdict per draft. Suggestions never
-- change nodes by themselves; applying one goes through the review service.
-- Rationale: docs/adr/0009-llm-reviewer.md.

-- +goose Up
CREATE TABLE review_suggestions (
  draft_id       uuid PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
  verdict        text NOT NULL CHECK (verdict IN ('approve', 'reject', 'merge', 'rescope', 'needs_human')),
  confidence     real NOT NULL CHECK (confidence BETWEEN 0 AND 1),
  reason         text NOT NULL DEFAULT '',
  patch          jsonb,
  merge_into     uuid REFERENCES nodes (id) ON DELETE SET NULL,
  rescope_to     text,
  model          text NOT NULL,
  prompt_version text NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  applied_at     timestamptz,
  applied_by     text,
  dismissed_at   timestamptz
);
CREATE INDEX review_suggestions_applied_idx ON review_suggestions (applied_at DESC) WHERE applied_at IS NOT NULL;

-- +goose Down
DROP TABLE review_suggestions;
