# ADR-0006: Commitments and quick capture (P7)

- Status: accepted (decisions taken by the user; pending review of the P7 branch)
- Date: 2026-10-19
- Phase: P7

## Context

The user wants to record their own plans and promises quickly. Before P7 a `plan` could only be created by an
agent (`lore_remember`) or the generic CLI; the UI had no create form, and there was no way to record a
promise ("I told Alice I'd send the report by Friday", "Bob owes me the API keys"). Promises differ from
plans: they always have a counterparty, a direction, often a due date, and they are binary (open / done).

This extends the schema (a new kind) and the MCP contract (a new tool), so it needs an ADR. The product decisions below were made by the user; this ADR records them and the
technical choices that follow.

## Decision

1. **New kind `commitment`** with attrs validated by `domain.CommitmentAttrs`:
   `direction` (`i_owe` default | `owed_to_me`), `counterparty` (required free text; no `person` kind),
   `due` (`YYYY-MM-DD`, optional), `commitment_status` (`open` default | `done` | `cancelled`),
   `done_at` (optional, set by the service when the status becomes `done` and the caller gave none),
   `origin` (`manual` default | `session` | `call` | `chat`; `call` is reserved for the future call-recording
   service, which is **not** part of P7). It is an ordinary writable kind: remember, propose, update,
   supersede. Global by default, like `plan`.
2. **Migration `00004_commitment.sql`** only widens the `nodes.kind` CHECK constraint and adds a partial index
   `(attrs->>'commitment_status', attrs->>'due') WHERE kind = 'commitment' AND status = 'active'`. No new
   table: a commitment is a node, so history, search, embeddings, graph and review work unchanged.
3. **Overdue is computed, never stored**: `commitment_status = open` and `due` < today (local date of the
   daemon's clock, `service.WithClock` in tests). A stored flag would need a daily job and would go stale.
4. **Summary** of a commitment is derived as `counterparty — title — due` (or without `— due`), clipped to
   120 runes, unless the author gives one (`domain.DeriveSummary`). This is what L0 lines and lists show.
5. **New MCP tool `lore_commitments`** (read-only): `status?` (`open` default, `done`, `cancelled`,
   `overdue`, `all`), `direction?`, `due_before?` (date, inclusive), `counterparty?` (case-insensitive
   substring), `project?` (that project + global; omitted = all). Output `{items, total}`; each item has
   `id, title, summary, direction, counterparty, due, commitment_status, done_at, origin, overdue, project`.
   Order: overdue first, then by `due` ascending (no due last), then newest. REST mirror:
   `GET /api/v1/commitments` with the same parameters plus `counterparties` (distinct values for
   autocomplete) and the five UI groups.
6. **Context reminder**: `lore_context` and the SessionStart bundle end with a section "My commitments":
   `i_owe`, open, overdue or due within 3 days, at most 5 lines, always L0. It is visible regardless of the
   project (commitments are personal), but a project-bound commitment of another project is skipped.
   Budget trimming drops it after changes, plans and decisions and before should-conventions;
   must-conventions are still never dropped. _(Amended by ADR-0010: must-rules beyond a ranked minimum of five may be cut, and the bundle says so.)_
7. **Quick capture** goes through existing writes: UI `POST /api/v1/nodes` (active right away, it is manual
   input), CLI `lore plan add` / `lore promise add|done|list` call the same service. "Done" is
   `lore_update` with `attrs.commitment_status = done` (`PATCH /api/v1/nodes/{id}` in REST).
8. **Extractor** prompt and JSON schema accept `commitment` drafts for explicit promises only ("I'll do X by
   Friday"), with a verbatim quote and `origin = session`. They go to the review queue like any draft.

## Alternatives

- **Commitment as a `plan` subtype** (`plan_status` + a flag): plans have steps and a kanban lifecycle;
  promises need counterparty and direction. Mixing them makes both screens and the agent query worse.
- **A separate `commitments` table**: duplicates versioning, search, embeddings and review for one more
  shape of data. A node with validated attrs costs nothing extra.
- **A `person` kind for counterparties** with edges: heavier input (pick or create a person first) for a
  single user; free text with autocomplete is enough and can be migrated later.
- **Stored `overdue` flag**: needs a scheduler and goes stale between runs.

## Consequences

- `lore_commitments` is new in the MCP tool list (golden `tools_list.json` changes); existing tools keep
  their fields. `lore_remember` descriptions mention `commitment`.
- The context bundle grows by at most 5 short lines, and only when something is overdue or due soon.
- Existing databases need `lore migrate` (00004) before the new daemon starts.
