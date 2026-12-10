-- One-line node summary for L0 rendering (detail levels, ADR-0003).
-- Rationale: docs/adr/0003-detail-levels.md. Existing rows are filled by
-- `lore migrate` right after this migration (Go derivation, store.Migrate).

-- +goose Up
ALTER TABLE nodes ADD COLUMN summary text NOT NULL DEFAULT '' CHECK (char_length(summary) <= 120);

CREATE OR REPLACE VIEW node_rows AS
SELECT id, kind, title, body, status, project_id, component_id, tags, attrs, confidence,
       evidence, update_of, created_by, version, valid_from, valid_to, embedding_status,
       created_at, updated_at, summary
FROM nodes;

-- +goose Down
DROP VIEW node_rows;
CREATE VIEW node_rows AS
SELECT id, kind, title, body, status, project_id, component_id, tags, attrs, confidence,
       evidence, update_of, created_by, version, valid_from, valid_to, embedding_status,
       created_at, updated_at
FROM nodes;
ALTER TABLE nodes DROP COLUMN summary;
