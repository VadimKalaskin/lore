# ADR-0003: Node summary and lore_context detail levels (L0/L1/L2)

- Status: accepted
- Date: 2026-10-19
- Phase: P3 (scope extended by the user, "Уровни детализации")

## Context

`lore_context` has a fixed token budget (4000 by default). Every item is rendered in one rich form, so the
budget runs out after a few dozen items. now asks for three representations per node: L0 (one line
≤ 120 chars: title + summary), L1 (key attrs by kind), L2 (the whole node, only via `lore_get`). The context
bundle mixes them (`detail`: `auto` | `l0` | `l1`) and demotes L1 → L0 before dropping items. This changes
the schema (new column) and the MCP contract (new inputs and an output field), hence this ADR.

## Decision

1. **Column** `nodes.summary text NOT NULL DEFAULT ''`, `CHECK (char_length(summary) <= 120)`, migration
   `00003_summary.sql`; `node_rows` gains `summary` (so `node_versions` snapshots carry it too). Summary is
   part of the node, not derived data: changing it is a new version.
2. **Derivation** (`domain.DeriveSummary`), used when the author gives none:
   - `convention` → `attrs.rule` (always, even if an author passed something else: the rule *is* the summary);
   - otherwise the first sentence of `body` (markdown headings/list markers skipped), cut at a word boundary
     to 120 chars with `…`;
   - empty body → `attrs.decision`, then `attrs.goal`, then empty.
3. **Where it is applied**: in `store` (`CreateNode`, `UpdateNode`), so every writer — MCP, CLI, REST,
   P4 ingesters calling the store directly — gets it without extra code. On update, a summary that was
   auto-derived is re-derived from the new body/attrs; an authored one is kept unless the patch sets it.
4. **Backfill**: the derivation is Go code, so the migration only adds the column; `lore migrate` then fills
   `summary` for rows where it is empty and derivation gives something (idempotent, no new versions —
   it is a one-time fill of a new field, not an edit). `lore serve` already refuses to start before migrate.
5. **Contract additions** (additive, nothing renamed or removed):
   - `lore_remember`, `lore_propose`, `lore_supersede.new`: optional `summary` (≤ 120 chars, error above);
   - `lore_update.patch`: `summary` is an allowed field;
   - `lore_get` / any node JSON: field `summary`;
   - `lore_context`: optional `detail` = `auto` (default) | `l0` | `l1`; anything else is a tool error;
   - `lore_search`: the `snippet` field carries the node's `summary` when the query matched the title only
     (FTS matched weight A but not B) or the body is empty; otherwise the body headline as before.
6. **Rendering**:
   - L0: `- [category] title — summary` cut to 120 chars (summary omitted when it repeats the title), then
     ` _(id: …)_`.
   - L1: decision → `decision` + first sentence of `consequences`; convention → rule + enforcement +
     `applies_to_paths`; plan → goal + step progress + next step; change → change_type, BREAKING, affected.
   - `auto`: must-conventions and the top 3 decisions by relevance in L1, everything else in L0.
7. **Budget**: the bundle collects more candidates than before (decisions 30, plans 30, changes 30; was
   5/10/10) and lets the budget decide. Over budget: demote L1 → L0 in trim order (changes, plans, decisions,
   should, must), then drop in the existing order (changes, plans, decisions, should); must-conventions are
   still never dropped. _(Amended by ADR-0010: must-rules beyond a ranked minimum of five may be cut, and the bundle says so.)_ `detail=l1` keeps the old behaviour of trimming whole items.

## Alternatives

- **Summary computed at read time, no column** — cannot hold an author's summary and does not show up in
  history; rejected.
- **SQL-only backfill** (regex for "first sentence") — would diverge from the Go derivation used on writes;
  rejected in favour of one Go function.
- **Goose Go migration** — fixes SQL migrations; the backfill step in `lore migrate` keeps the SQL files
  pure.
- **New `summary` field in lore_search hits** — says "summary instead of snippet"; reusing `snippet`
  keeps the hit shape unchanged for clients.

## Consequences

- Shared packages change: `domain.Node.Summary`, store queries (`InsertNode`, `UpdateNode`, search selects),
  migration 00003. Other phases rebase onto it; P4 ingesters get summaries for free.
- MCP goldens change: `tools_list` (new inputs), `lore_get` outputs (new field), context bundles (L0 lines).
- The DoD "auto fits ≥ 2× the items of l1 at 4000 tokens" only binds when there are more candidates than
  fit; on a small dataset it is checked by `TestContextAutoFitsTwiceL1`.
