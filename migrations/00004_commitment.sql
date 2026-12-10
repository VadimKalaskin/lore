-- Commitments: promises made by or to the user (kind = commitment).
-- Rationale: docs/adr/0006-commitments.md. Overdue is computed from attrs, not stored.

-- +goose Up
ALTER TABLE nodes DROP CONSTRAINT nodes_kind_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_kind_check CHECK (kind IN (
  'project', 'component', 'decision', 'convention', 'plan', 'commitment', 'change',
  'note', 'term', 'ticket', 'commit', 'source'));

CREATE INDEX nodes_commitment_open_idx ON nodes ((attrs ->> 'commitment_status'), (attrs ->> 'due'))
  WHERE kind = 'commitment' AND status = 'active';

-- +goose Down
DROP INDEX nodes_commitment_open_idx;
-- Edges and versions go with the nodes (ON DELETE CASCADE).
DELETE FROM nodes WHERE kind = 'commitment';
ALTER TABLE nodes DROP CONSTRAINT nodes_kind_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_kind_check CHECK (kind IN (
  'project', 'component', 'decision', 'convention', 'plan', 'change',
  'note', 'term', 'ticket', 'commit', 'source'));
