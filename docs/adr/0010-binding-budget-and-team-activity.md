# ADR-0010: Budget for binding rules, and team activity in the context

- Status: accepted
- Date: 2026-12-14
- Amends: ADR-0003 §7 (budget), ADR-0006 §4 (trim order)

## Context

Measured on a real installation (26 projects, about 1,300 active conventions, 900 of them `must`, most of
them extracted from sessions and documents and approved in review):

1. **The budget did not hold.** ADR-0003 kept the rule that must-conventions are never dropped. Projects had
   100–380 of them, so the SessionStart hook (budget 1,500 tokens) injected 4,000–20,600 tokens, and
   `lore_context` (4,000) spent the whole budget on rules: decisions, plans and changes never reached the
   agent in the projects that need them most.
2. **The bundle was invisible over MCP.** `lore_context` sent the markdown as text content and only metadata
   as structured content. Claude Code gives the model the structured content of a tool that declares an output
   schema, so the agent saw `{project, tokens, truncated}` and nothing else.
3. **Commits never reached an agent.** lore imports every commit (author, files, branch, tickets), but no tool
   or bundle section used them, so "who on the team did what and where" needed a free-text search.

## Decision

1. `lore_context` returns the bundle in a new structured field `markdown` as well as in text content.
2. Conventions in the bundle are ordered by `compareBinding`: must before should; rules whose glob matches the
   edited path; rules created by a person or an agent before rules created by `ingest:*`; component, then
   project, then global, then conditional rules; categories security, review, deploy, branching,
   commit_style, api_contract, testing, tooling, code_style, naming, docs, other; most recently updated first.
3. Budget: after the L1 → L0 demotion, rules (must + should) may take at most **60%** of `max_tokens` while
   other sections still have items; should-rules are cut first, then must-rules from the end of the order.
   Then the old order applies (team activity, changes, plans, decisions, commitment reminders, should), and
   finally must-rules from the end. The **5** most important must-rules are never cut; if they alone exceed the
   budget, a warning says so. If the other sections were cut anyway, cut must-rules get their room back. A
   cut must-rule is announced: "N more binding rule(s) did not fit the budget and still apply: call
   lore_conventions(…)".
4. New read-only MCP tool `lore_activity` (REST `GET /api/v1/activity`): non-merge commits of the last 1–90
   days (default 7) grouped by author (names merged case- and whitespace-insensitively), with areas, tickets,
   branches and the latest commits; filters `project` (a cwd inside a component narrows to it), `path`,
   `author`. At most 3,000 commits are read per call.
5. `lore_context` and the SessionStart bundle get "Team activity (7 days, from commits)": one L0 line per
   author (up to 6), only for a known project. It is the first section demoted and dropped.

## Alternatives

- **Keep "must is never dropped" and raise the SessionStart budget.** 20,000 tokens at every session start is
  a tax on every conversation, and the rules that matter drown among style rules.
- **Only cap, no ranking.** A cap without an order keeps an arbitrary (alphabetical) subset.
- **Remove the output schema of `lore_context`.** Would also fix visibility, but breaks clients that read the
  metadata; adding a field is additive.
- **Feed commits through `lore_search`.** Already possible and not used: agents do not search for teammates'
  work they do not know about. Activity has to be pushed in the bundle and answerable with one call.
- **A separate `person` kind.** Not needed for the digest; author names come from git. Normalisation through
  `.mailmap` or an alias map can come later.

## Consequences

- Agents in large projects see decisions, changes and teammates' activity again; the cost is that some
  must-rules are only announced, not listed, and the agent must call `lore_conventions` for the file it edits.
  The bundle tells it so.
- Rules written by people and agents outrank extracted ones in the bundle, which also reduces the damage of
  over-eager extraction.
- Contract changes are additive: a structured field, a tool, an endpoint, a bundle section.
