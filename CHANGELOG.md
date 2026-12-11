# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/) (pre-1.0: minor versions may contain breaking changes, which are
always listed under **Breaking**).

## [Unreleased]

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

[Unreleased]: https://github.com/VadimKalaskin/lore/compare/v0.1.2...HEAD
[0.1.2]: https://github.com/VadimKalaskin/lore/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/VadimKalaskin/lore/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/VadimKalaskin/lore/releases/tag/v0.1.0
