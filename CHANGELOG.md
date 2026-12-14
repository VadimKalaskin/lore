# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/) (pre-1.0: minor versions may contain breaking changes, which are
always listed under **Breaking**).

## [Unreleased]

## [0.3.0]

**Upgrade:** run `lore migrate` after installing, then restart the daemon (`lore serve` refuses to start on the
old schema). Migration 00006 only adds an index.

### Added

- **Team activity** ([ADR-0010](docs/adr/0010-binding-budget-and-team-activity.md)): the new MCP tool
  `lore_activity` (REST `GET /api/v1/activity`) answers "who committed what, where and for which ticket" from
  the git history lore already imports: commits grouped by author with areas (components or top-level
  directories), ticket keys, branches and the latest commits, for a project, a component, a file or an author.
  `lore_context` and the SessionStart hook get a short "Team activity (7 days, from commits)" section, the
  first one cut when the budget is short.

- `lore queue failed | retry [id…] | purge [id…]`: list failed jobs with their last error, re-queue them with a
  fresh attempt budget, or forget them. `lore doctor` points to them when jobs failed.

- Node page: **Restore** on an older version in History writes its content (title, summary, body, tags,
  attrs) back as a new version; status and links stay. Not offered for components and commitments.
- `lore serve --embed-batch N` (1–16) for hosts where a full embedding batch is slow; background embedding
  requests carry `X-Lore-Background: 1`.


### Changed

- The embedding queue embeds active nodes before superseded and archived ones (migration 00006 adds a
  matching partial index), so fresh knowledge becomes searchable first after a backfill.


### Fixed

- Sessions in a linked git worktree (a sibling checkout made by `git worktree add`, or Claude Code's
  `.claude/worktrees/<name>`, even after it was removed) resolve to the repository's project and component
  instead of global knowledge: context, drafts, writes and `path` arguments. `lore projects scan` no longer
  treats a linked worktree as a repository of its own.
- The job queue no longer piles up failures that need no attention: a session transcript that is gone (scratch
  and temporary sessions are deleted after they end) completes as `gone`; a job interrupted because the daemon
  stops is re-queued without using an attempt. A `claude -p` run that hit the timeout says "timed out after
  15m0s" instead of "signal: killed", and its error printed on stdout reaches `last_error`.
- `lore_context` now puts the markdown bundle into the structured content as well (`markdown` field). Claude
  Code shows the model the structured content of a tool with an output schema, so agents saw only
  `{project, tokens, truncated}` and none of the conventions or decisions.
- The context bundle and the SessionStart hook respect their token budget on projects with hundreds of
  must-conventions (it was exceeded 5–14×: 1,500 tokens asked, up to 20,000 injected). Rules may take at most
  60% of the budget while other sections have items; must-rules are ranked (rules for the edited path, rules
  stated by a person or an agent before extracted ones, the component before the project before global,
  security / review / deploy before style) and only the five most important are never cut. Cut rules are
  announced with a pointer to `lore_conventions`. Budget trimming works in batches, which also makes
  `lore_context` on large projects several times faster.

- `lore_remember` with `update_of` and links commits the new version and its links together: a link that
  cannot be stored no longer leaves an edited node behind.
- The background embedding worker has its own Ollama client, so a failing batch no longer puts interactive
  search on cooldown.

## [0.2.1]

### Added

- Provider shorthands for the extractor and the reviewer: `nvidia` (free Nemotron 3 Ultra by default),
  `openrouter`, `gemini`, `groq`, `deepseek`, `mistral`, `ollama`, `lmstudio`. Each is `type: openai` with the
  provider's base URL and key variable filled in. Guide: `docs/providers.md`.
- `~/.config/lore/env` (next to `config.yaml`, mode 600): API keys for services started by launchd or systemd,
  which do not see shell-profile variables. The real environment wins.
- README: installing on Linux from release archives (checksum-verified), and a "bring your own model" section.

### Fixed

- Answers from reasoning models that start with `<think>…</think>` or wrap the JSON in prose are parsed instead
  of failing.

## [0.2.0]

### Upgrade notes

- Run `lore migrate` before starting the new daemon (migration 00005 adds `review_suggestions`).
- The reviewer is on by default in `suggest` mode with `claude_cli` / `opus` and at most 100 model calls a day.
  Set `reviewer: { type: noop }` to turn it off.

### Added

- **LLM inbox reviewer** ([docs/reviewer.md](docs/reviewer.md), [ADR-0009](docs/adr/0009-llm-reviewer.md)). A
  new `reviewer:` config section (default `claude_cli` with `opus`, `daily_limit: 100`, `mode: suggest`)
  makes `lore serve` suggest a verdict for every draft — approve, reject, merge, rescope or needs_human — with a
  confidence and a reason, based on similar active nodes, the project's conventions and your past decisions on
  similar drafts. Suggestions are stored in the new `review_suggestions` table (migration 00005) and never
  change the graph by themselves.
- Opt-in `mode: auto` applies confident reject / merge / rescope suggestions (`auto_threshold`, default 0.9)
  as `reviewer:<model>` with `auto-review:` reasons. **Approve is never automatic**; config validation rejects
  it in `auto_actions`. Every automatic action is reversible.
- `lore review suggest`, `lore review auto` and `lore review eval` (read-only replay on your past decisions:
  confusion matrix, precision per confidence threshold, coverage). `lore review` shows the suggestion and
  accepts it with `y`.
- REST: `suggestion` and `verdicts` in `GET /api/v1/review` (new `verdict` filter),
  `POST /api/v1/drafts/{id}/suggestion/apply|dismiss`, `POST /api/v1/drafts/{id}/reopen` (undo a reject, a
  merge or an automatic rescope), `GET /api/v1/review/auto`; `reviewer` in `/api/v1/health` and the Health
  report.
- Inbox: verdict badges, `s` to accept a suggestion, a verdict filter, "Accept confident ≥ threshold" for
  reject / merge / rescope, and an auto-review history with Undo. Health shows the reviewer's state and budget.

### Changed

- The extractor's `claude -p` and HTTP provider code moved into a shared `internal/llm` package used by both
  the extractor and the reviewer; behaviour and error messages are unchanged.

## [0.1.2]

### Fixed

- Health: `ollama` and `extractor` were always `unknown`. `lore serve` now probes them in the background
  (Ollama every 30 s, the extractor every 5 min, the same checks as `lore doctor`) and `/api/v1/health`
  reports `ok`/`down` with `*_detail` and `*_checked_at`. The Health screen shows the reason, and the header
  badge turns yellow when either is down.
- Web UI: readable graph labels (fcose layout) and a balanced projects map for small graphs.

## [0.1.1]

### Fixed

- `lore install launchd`, `install systemd` and `install claude` now point at Homebrew's stable
  `<prefix>/bin/lore` link instead of the versioned `Caskroom/lore/<version>/lore` path, so the daemon and
  the Claude Code hooks keep working after `brew upgrade`. If you installed 0.1.0 with Homebrew, re-run those
  commands after upgrading.
- The cask's post-install hint lists the real install subcommands.

## [0.1.0]

First public release.

### Added

- **Knowledge graph:** typed nodes (`decision`, `convention`, `change`, `plan`, `commitment`, `note`, `term`,
  `source`, `commit`, `ticket`, `project`, `component`) with validated attributes; edges (`supersedes`,
  `relates_to`, `depends_on`, `implements`, `affects`, `derived_from`, `contradicts`); supersede lifecycle
  and full version history.
- **Convention resolution:** global → project → component → file path.
- **MCP server** (Streamable HTTP, `127.0.0.1:7777/mcp`) with the tools `lore_context`, `lore_conventions`,
  `lore_search`, `lore_get`, `lore_neighbors`, `lore_remember`, `lore_propose`, `lore_update`,
  `lore_supersede` and `lore_commitments`, plus the resource `lore://project/{slug}/conventions`.
- **Hybrid search:** PostgreSQL full-text (RU + EN) and bge-m3 vectors via Ollama, fused with RRF; falls back
  to full-text only without Ollama.
- **Context bundles** with L0/L1/L2 detail levels and a token budget.
- **Claude Code integration:** `lore install claude` (MCP registration, SessionStart/SessionEnd hooks,
  instruction block in `CLAUDE.md`, with a diff and confirmation).
- **Ingestion:** read-only git poller (commits, ticket keys), docs import (`CLAUDE.md`, `AGENTS.md`,
  `docs/**/*.md`), session transcripts. Secret redaction and a file denylist run before anything is stored.
- **Draft extraction** with providers `claude_cli`, `openai` (any OpenAI-compatible API: OpenAI, OpenRouter,
  Ollama, LM Studio, vLLM) and `anthropic`. Extracted items always go to a review inbox with a verbatim quote.
- **Web UI** (React) embedded in the binary: project graph, search, review inbox, conventions matrix, plans and
  promises, timeline, health report.
- **CLI** for all operations: `remember`, `search`, `context`, `conventions`, `supersede`, `review`,
  `promise`, `plan`, `export md` (Obsidian vault), `backup`/`restore`, `doctor` and more.
- **Background services:** `lore install launchd` (macOS) and `lore install systemd` (Linux user units) for
  the daemon, a 10-minute sync and a daily backup.
- **Docker:** daemon image and an all-in-one compose (lore + PostgreSQL/pgvector + optional Ollama).
- **Demo dataset:** `lore demo seed` / `lore demo reset` with a fictional company, Acme, and a public eval
  golden set (37 RU/EN queries; hybrid recall@5 0.97, full-text only 0.92).
- Releases for macOS and Linux (amd64/arm64), a Homebrew cask and a multi-arch GHCR image.

[Unreleased]: https://github.com/VadimKalaskin/lore/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/VadimKalaskin/lore/compare/v0.2.1...v0.3.0
[0.2.1]: https://github.com/VadimKalaskin/lore/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/VadimKalaskin/lore/compare/v0.1.2...v0.2.0
[0.1.2]: https://github.com/VadimKalaskin/lore/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/VadimKalaskin/lore/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/VadimKalaskin/lore/releases/tag/v0.1.0
