# lore

Local knowledge graph (decisions, conventions, plans, changes) for one developer, served to
Claude Code agents in every repository over MCP, with a web UI. The spec is [the design docs](the design docs).

- One Go binary `lore`: MCP (Streamable HTTP) + REST + embedded UI on `127.0.0.1:7777`.
- PostgreSQL 17 + pgvector in Docker on `127.0.0.1:5433`.
- Ollama `bge-m3` for embeddings (optional at runtime: search degrades to full-text).

## Install from scratch

Prerequisites: Go 1.26, Node 20+ (UI build), Docker Desktop, Homebrew, Claude Code. In a clone of this repo
(`~/code/lore`), five commands:

```bash
brew install ollama && brew services start ollama   # 1. embeddings server (Metal)
ollama pull bge-m3                                  # 2. embedding model
docker compose -f deploy/docker-compose.yml up -d   # 3. PostgreSQL 17 + pgvector on 127.0.0.1:5433
make build && bin/lore migrate                     # 4. binary with the embedded UI, then the schema
bin/lore install claude                            # 5. MCP + hooks + ~/.claude/CLAUDE.md block (diff, asks y/N)
```

Run the daemon, the sync and the daily backup under launchd (or just the daemon in a terminal: `bin/lore serve`):

```bash
bin/lore install launchd --dry-run     # show the three plists and launchctl commands
bin/lore install launchd               # apply after answering y; `bin/lore uninstall launchd` reverts
```

| Agent | Runs | When |
|-------|------|------|
| `io.github.vadimkalaskin.lore.serve` | `lore serve` (MCP, REST, UI, workers) | at login; restarted if it exits (KeepAlive) |
| `io.github.vadimkalaskin.lore.sync` | `lore sync git; lore import docs` | every 10 minutes |
| `io.github.vadimkalaskin.lore.backup` | `lore backup` | daily at 03:00 (on wake if the Mac was asleep) |

All three run the binary at the path `install` was called with, so run `install launchd` from
`~/code/lore` and keep `bin/lore` in place. Agent output goes to `~/Library/Logs/lore/`
(`serve.*.log`, `sync.*.log`, `backup.*.log`). After a reboot the daemon starts by itself; if PostgreSQL is
not up yet it exits and launchd retries every 15 s.

On Linux the same three jobs run as systemd user units (`bin/lore install systemd`); see [docs/linux.md](docs/linux.md).

Then register repositories and seed the knowledge base:

```bash
bin/lore projects scan                 # projects and components from `roots`
bin/lore import docs                   # CLAUDE.md, AGENTS.md, docs/**/*.md as redacted `source` nodes + queued extraction
deploy/seed/p2-conventions.sh           # key conventions and decisions entered by hand (re-runnable)
```

Check the result with `bin/lore doctor`. Only `FAIL` lines are fatal; Ollama and the claude CLI are
reported as `WARN` when missing because the system works without them (degraded search, no extraction).

## Configuration

`~/.config/lore/config.yaml` (override the path with `--config` or `$LORE_CONFIG`). Without a file the
built-in defaults below are used:

```yaml
listen: 127.0.0.1:7777
database_url: postgres://lore:lore@127.0.0.1:5433/lore?sslmode=disable
roots: [~/code, ~/work]
exclude: ["**/node_modules/**", "**/vendor/**", "**/.dart_tool/**"]
projects:
  acme-api:
    components: [src/assistant-gateway, src/auth-service, src/news, src/be]
ticket_patterns: ['\b[A-Z][A-Z0-9]+-\d+\b']
ollama: { url: http://127.0.0.1:11434, model: bge-m3 }
extractor: { type: claude_cli, min_session_turns: 6, daily_limit: 30, model: sonnet, timeout: 15m }
secrets_denylist: ['.env*', '*sa.json', '*.pem', '*.key', 'id_rsa*']
log_dir: ~/Library/Logs/lore
backup: { dir: ~/lore-backups, container: lore-postgres, keep: 14 }
```

`$LORE_DATABASE_URL` and `$LORE_LISTEN` override the corresponding keys.

### Extractor

`extractor.type` selects the LLM that turns sources into review drafts: `claude_cli` (default, runs
`claude -p`), `openai` (any OpenAI-compatible Chat Completions endpoint), `anthropic` (Messages API) or
`noop`. API keys are read from an environment variable (`api_key_env`), never from the config file;
`model` is required for `openai` and `anthropic`.

```yaml
# OpenAI (key in $OPENAI_API_KEY)
extractor: { type: openai, model: gpt-4.1-mini }
# Ollama / LM Studio via the OpenAI-compatible API: no key needed on loopback
extractor: { type: openai, model: qwen2.5:14b, base_url: http://127.0.0.1:11434/v1 }
# Anthropic (key in $ANTHROPIC_API_KEY)
extractor: { type: anthropic, model: claude-sonnet-4-5 }
```

See [docs/extractors.md](docs/extractors.md) for all options.

## Usage

```bash
lore projects scan                      # register repositories under `roots` as project/component nodes
lore remember --kind convention --project acme-api \
  --title "Start every commit message with the Jira ticket key" \
  --attrs '{"category":"commit_style","enforcement":"must","key":"commit.prefix"}'
lore search "какие WS actions у ассистента" --project ~/work/acme-mobile
lore get <id> --history
lore update <id> --patch '{"attrs":{"enforcement":"must"}}' --reason "made strict"
lore supersede <old-id> --title "New decision" --body "..." --reason "why the old one is wrong"
lore conventions --project ~/code/acme-api/src/assistant-gateway
lore context --project ~/code/acme-api --task "rename a WS action"   # --detail auto|l0|l1
```

Search is hybrid: full-text (russian + english) and bge-m3 vectors fused with Reciprocal Rank Fusion
(docs/adr/0002-embeddings.md). `lore serve` embeds new and changed nodes in the background and backfills
old ones; while Ollama is down writes keep working, search answers full-text only with `degraded: true`,
and the worker catches up when Ollama is back.

Every node has a one-line `summary` (≤ 120 chars; a convention's rule, otherwise the first sentence of the body
unless the author writes one). `lore_context` renders must-conventions and the top 3 decisions with their key
fields (L1) and everything else as one-liners with ids (L0); over budget it demotes L1 → L0 before dropping
items. Full nodes (L2) come from `lore_get` (docs/adr/0003-detail-levels.md).

```bash
lore embed                              # embed all pending nodes now (--retry-failed, --all after a model change)
lore eval                               # recall@5 / MRR on eval/queries.yaml (S5); --fts-only for degraded mode
lore eval context                       # lore_context latency p50/p95, bundle size and items (S4); --detail l1 to compare
```

Daemon and Claude Code integration:

```bash
lore serve                              # MCP on http://127.0.0.1:7777/mcp, REST on /api/v1
lore install claude --dry-run           # print the diff for ~/.claude/settings.json, ~/.claude/CLAUDE.md and the MCP command
lore install claude                     # same, then apply after answering y (backups: *.lore-backup-<time>)
echo '{"cwd":"'$PWD'"}' | lore hook session-start   # what a new session gets injected (empty if the daemon is down)
```

Automatic ingestion. Everything is redacted first; LLM output only ever becomes drafts:

```bash
lore sync git [--project X]             # new commits of every repo (read-only, never fetches); first run: last 180 days
lore import docs [--no-extract]         # sources from CLAUDE.md/AGENTS.md/docs/**/*.md; changed files queue extraction
lore import claude-memory               # ~/.claude/projects/*/memory/*.md (read-only)
lore queue status                       # jobs by type/status and the review queue size
lore queue run                          # process ready jobs now (`lore serve` does this continuously)
lore review                             # inbox: [a]pprove, [e]dit+approve in $EDITOR, [r]eject, [m]erge-into
```

The SessionEnd hook only queues the transcript (directly in PostgreSQL, or a spool file when it is down) and
exits in well under 200 ms; the daemon's worker skips sessions shorter than `min_session_turns`, spends at most
`daily_limit` `claude -p` calls a day (sessions first, the rest waits for midnight) and stores only
`source(uri, hash)` plus drafts with a verbatim quote, never the transcript. Rejected quotes are never proposed
again; re-running an unchanged document or transcript creates nothing.

MCP tools (contract): `lore_context`, `lore_conventions`, `lore_search`, `lore_get`,
`lore_neighbors`, `lore_remember`, `lore_propose`, `lore_update`, `lore_supersede`, plus the resource
`lore://project/{slug}/conventions`. The SessionStart hook has a hard 1.5 s budget and prints nothing when the
daemon is unavailable, so Claude Code starts normally either way.

`--project` takes a slug or an absolute path; a path resolves to the project and component by the longest
matching prefix. Every write records a version in `node_versions`; superseded nodes stay in history but are
never returned as current (`--include-inactive` shows them).

## Updating

```bash
cd ~/code/lore && git pull                         # or merge the new phase branch
make build                                                  # rebuilds bin/lore in place (the agents point at it)
bin/lore migrate                                           # applies new migrations; a no-op otherwise
launchctl kickstart -k gui/$(id -u)/io.github.vadimkalaskin.lore.serve    # restart the daemon on the new binary
bin/lore install launchd --dry-run                         # only if deploy/launchd/ changed: shows the plist diff
bin/lore doctor
```

The sync and backup agents start a new process on every run, so they pick up the new binary without a restart.
Run `lore backup` before an update that brings migrations.

## Backup and restore

```bash
lore backup                                            # pg_dump -Fc → ~/lore-backups/lore-YYYYMMDD.dump
lore restore ~/lore-backups/lore-20261019.dump   # shows source and target, asks y/N
lore restore <file> --yes                              # no question (scripts)
```

- `pg_dump` and `pg_restore` run inside the PostgreSQL container (`docker exec lore-postgres …`), so no local
  PostgreSQL client is needed, but Docker must be running. Before doing anything both commands check that the
  container publishes 5432 on the port of `database_url`, so they never work on a database other than the
  configured one.
- The dump goes to a temporary file, is fsynced and renamed: a failed dump never replaces a good one. A second
  run on the same day replaces that day's file. Only the newest `backup.keep` (14) `lore-YYYYMMDD.dump` files
  are kept; other files in the directory are never deleted.
- `restore` replaces everything the dump contains in the database of `database_url` in one transaction
  (`pg_restore --clean --if-exists --single-transaction`): on any error nothing changes. Before that it saves
  the current database to `lore-pre-restore-<time>.dump` in the backup directory (`--no-safety-dump` skips
  it; these files are not rotated, delete them by hand). Stop the daemon first so nothing writes in between:

  ```bash
  launchctl bootout gui/$(id -u)/io.github.vadimkalaskin.lore.serve
  bin/lore restore ~/lore-backups/lore-20261019.dump
  bin/lore migrate                                     # if the dump is older than the binary
  launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/io.github.vadimkalaskin.lore.serve.plist
  bin/lore doctor
  ```

- Lost the Docker volume: `docker compose -f deploy/docker-compose.yml up -d` creates an empty database, then
  `lore restore` the newest dump into it.
- `lore doctor` warns when there is no dump or the newest one is older than two days.

### Checking a backup without touching the working database

Restore into a throw-away container on another port and compare it with the live database. This is how the P6
DoD check was done on 2026-10-19: a 25 MB dump of 4034 nodes, all counts matched, `doctor` and `search` worked
on the copy.

```bash
docker run -d --rm --name lore-restore-check -p 127.0.0.1:55433:5432 \
  -e POSTGRES_USER=lore -e POSTGRES_PASSWORD=lore -e POSTGRES_DB=lore pgvector/pgvector:pg17
printf 'database_url: postgres://lore:lore@127.0.0.1:55433/lore?sslmode=disable\nbackup: { container: lore-restore-check }\n' > /tmp/lore-check.yaml
bin/lore --config /tmp/lore-check.yaml restore --yes --no-safety-dump ~/lore-backups/lore-$(date +%Y%m%d).dump
Q="SELECT (SELECT count(*) FROM nodes), (SELECT count(*) FROM edges), (SELECT count(*) FROM node_versions)"
docker exec lore-postgres psql -U lore -d lore -Atc "$Q"           # live
docker exec lore-restore-check psql -U lore -d lore -Atc "$Q"      # copy: the same numbers
bin/lore --config /tmp/lore-check.yaml search "commit style"        # search works on the copy
docker stop lore-restore-check                                       # --rm deletes the container
```

The automated version is `TestBackupRestoreRoundTrip` in `internal/backup`: data → backup → empty database →
restore → nodes, history, edges and the migration version are back; then the same over a non-empty database.

## Markdown export (Obsidian)

```bash
lore export md --out ~/lore-vault                  # active nodes, commits skipped
lore export md --out ~/lore-vault --with-commits   # commits too (thousands of files)
```

One file per active node at `<project>/<kind>/<title>-<id8>.md` (global nodes under `_global/`; a project's own
note is `<project>/<project>.md`). Each file has YAML frontmatter (`id`, `title`, `kind`, `status`, `project`,
`component`, `tags`, `summary`, `attrs`, `version`, timestamps, `lore_export: true`), the body, and a
`## Links` list of the node's outgoing edges as `[[path|title]]` wiki-links (`belongs_to` included), so
Obsidian's graph and backlinks work. The output is deterministic: a re-export rewrites only the notes that
changed, which keeps the `git diff` of a vault repository small. Notes of nodes that are gone (superseded,
archived, purged) are deleted, but only files that carry `lore_export: true`. Your own notes, `.obsidian/` and
`.git/` are left alone, and an export never overwrites a foreign file at one of its paths: it stops with an error.

## Rollback / uninstall

```bash
bin/lore uninstall launchd --dry-run       # show what would be booted out and deleted
bin/lore uninstall launchd                 # stop and remove the serve, sync and backup agents (asks y/N)
claude mcp remove lore --scope user        # unregister the MCP server
```

Then remove the Claude Code hooks by hand (there is no `uninstall claude`):

- `~/.claude/settings.json`: delete the `SessionStart` and `SessionEnd` entries whose command ends in
  `lore hook session-start` / `lore hook session-end`. If nothing else changed since, restoring the
  `settings.json.lore-backup-<time>` copy made by `install claude` does the same.
- `~/.claude/CLAUDE.md`: delete the block from `<!-- lore:begin -->` to `<!-- lore:end -->`.

Claude Code then works as before. The data stays in the `lore-pgdata` Docker volume and the dumps in
`~/lore-backups/`. `docker compose -f deploy/docker-compose.yml down` stops PostgreSQL and keeps the
volume (`down -v` deletes it: take a backup first). Other MCP clients: [docs/clients.md](docs/clients.md).

## Development

```bash
make build       # npm ci + vite build of web/ (embedded UI) + go build -o bin/lore
make lint        # go vet + staticcheck
make test        # all tests; integration tests start pgvector/pgvector:pg17 via testcontainers-go
make test-short  # unit tests only, no Docker needed
make sqlc        # regenerate internal/store/dbq from internal/store/queries/*.sql
cd web && LORE_URL=http://127.0.0.1:7777 npm run dev   # UI with hot reload, API proxied to the daemon
```

Work goes by phases, one branch per phase `phase/pN-<slug>`.
Open questions and the defaults picked for them live in [docs/OPEN_QUESTIONS.md],
architecture decisions in [docs/adr/](docs/adr/).
