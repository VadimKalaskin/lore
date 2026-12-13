# lore

**Typed, reviewable memory for coding agents.** Decisions, conventions, API changes and promises that your
agents actually see and follow in every repository, served over MCP. Local-first, with no cloud and no telemetry.

[![CI](https://github.com/VadimKalaskin/lore/actions/workflows/ci.yml/badge.svg)](https://github.com/VadimKalaskin/lore/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[Русская версия](README.ru.md)

![lore web UI: project graph](docs/screens/graph.png)

## Why

Coding agents start every session with amnesia. You explain the commit format, the error-handling rule and
why you picked cursors over offsets, and next week you explain it again. Most memory tools answer this by
saving "observations" from sessions and running a semantic search over them. That works for recall, but it
doesn't tell an agent *which rules are binding* or *which decision replaced which*.

lore treats engineering knowledge as structured data:

- **Typed nodes with validated fields.** A `decision` has context, alternatives and consequences. A
  `convention` has a rule, `must`/`should` enforcement and the paths it applies to. A `change` records an API
  contract, schema or dependency change and whether it breaks things. There are also `plan`, `commitment`,
  `note`, `term` and more.
- **A lifecycle, not a pile.** A new decision *supersedes* the old one, which moves to history instead of
  being deleted. Every edit is versioned.
- **Conventions resolve like CSS.** Rules cascade global → project → component → file, using the longest
  path prefix. An agent editing `services/billing/invoice.go` gets exactly the rules for that file.
- **A graph across projects.** A breaking API change in `acme-api` `affects` `acme-web` and `acme-mobile`, and
  agents working there see it.
- **The LLM never writes directly.** Anything extracted from docs or sessions lands in a review inbox as a
  draft with a verbatim quote. It becomes active only after you approve it. An optional LLM reviewer
  suggests a verdict for each draft (approve, reject, merge, rescope) learned from your past decisions; it can
  clear confident rejects and duplicates on its own, reversibly, but never approves.
- **Hybrid search, RU + EN.** Full-text plus bge-m3 vectors fused with RRF. Without Ollama it falls back to
  full-text and keeps working.

## How agents use it

At the start of a Claude Code session, a hook injects the binding conventions and the key decisions for the
current repository (it has a hard 1.5 s budget and stays silent if the daemon is down). During the session
the agent uses MCP tools:

| Tool | What it does |
|---|---|
| `lore_context` | Compact bundle for a project and task: must-conventions and top decisions in full, the rest as one-liners, within a token budget |
| `lore_conventions` | Conventions in effect for a project, component or file path |
| `lore_resolve` | Look up a project by slug, absolute path or Git remote |
| `lore_checkpoint` / `lore_resume` | Save versioned progress and resume open work |
| `lore_lessons` | Find local solutions and reviewed shared lessons, or propose a draft |
| `lore_search` | Hybrid search with optional project and global scope, or exact task lookup |
| `lore_get` / `lore_neighbors` | A full node with edges and history / the subgraph around it |
| `lore_remember` / `lore_propose` | Store knowledge as active / as a draft for review |
| `lore_update` / `lore_supersede` | Patch a node / replace it with a reason |
| `lore_commitments` | Who promised what to whom, overdue first |

Works with Claude Code out of the box (`lore install claude`). Cursor, Codex and any other MCP client can use
the same endpoint `http://127.0.0.1:7777/mcp` (see [docs/clients.md](docs/clients.md)).

See [agent handoffs](docs/handoffs.md) for a worked example, scope rules and recovery.

## Where knowledge comes from

1. **You and your agents**, through MCP or the CLI (`lore remember`, `lore promise add`, quick capture in the
   UI).
2. **Git:** a read-only poller turns commits into `commit` nodes and links ticket keys. No LLM involved.
3. **Docs:** `CLAUDE.md`, `AGENTS.md`, `docs/**/*.md` and ADRs become `source` nodes, and drafts are
   extracted from them.
4. **Claude Code sessions:** a SessionEnd hook queues the transcript. A worker extracts drafts (with quotes)
   and never stores the transcript itself.

Before anything is stored it goes through secret redaction and a file denylist.

### Bring your own model

A model is used for two optional jobs: extracting drafts and reviewing the inbox. Pick a provider per job:

| | Provider | Cost |
|---|---|---|
| default | `claude -p` (your Claude Code subscription) | included in your plan |
| free | NVIDIA Nemotron (`type: nvidia`), Google Gemini free tier, OpenRouter `:free` models, Groq | free, rate-limited; prompts may be logged |
| paid API | OpenAI, Anthropic, DeepSeek, Mistral, any OpenAI-compatible endpoint | per token |
| local | Ollama, LM Studio | free, nothing leaves your machine |

```yaml
# ~/.config/lore/config.yaml: free inbox review with NVIDIA Nemotron
reviewer:
  type: nvidia
```

```bash
# keys go to ~/.config/lore/env (chmod 600), never into config.yaml
mkdir -p ~/.config/lore && echo 'NVIDIA_API_KEY=nvapi-...' >> ~/.config/lore/env && chmod 600 ~/.config/lore/env
```

All options, privacy notes and how to compare models on your own history: [docs/providers.md](docs/providers.md).

## Screenshots

| Review inbox | Conventions matrix |
|---|---|
| ![Inbox: drafts with verbatim evidence](docs/screens/inbox.png) | ![Conventions resolved global → project → path](docs/screens/conventions.png) |
| **Hybrid search** | **Plans and promises** |
| ![Search results across kinds](docs/screens/search.png) | ![Plans kanban](docs/screens/plans.png) |

## Quickstart

Requirements: macOS or Linux, Docker, optionally [Ollama](https://ollama.com) for semantic search.

```bash
# 1. Install the binary (Linux: see below)
brew install --cask vadimkalaskin/tap/lore

# 2. Start PostgreSQL 17 + pgvector (127.0.0.1:5433) and create the schema
curl -fsSLO https://raw.githubusercontent.com/VadimKalaskin/lore/main/deploy/docker-compose.yml
docker compose -f docker-compose.yml up -d
lore migrate

# 3. Optional: embeddings for semantic search
ollama pull bge-m3

# 4. Connect Claude Code and run the daemon in the background
lore install claude          # MCP server + hooks + a short instruction block in ~/.claude/CLAUDE.md (shows a diff, asks y/N)
lore install launchd         # macOS; on Linux: lore install systemd
lore projects scan           # register repositories under ~/code (configurable)
lore doctor
```

Open the UI at <http://127.0.0.1:7777>.

### Install on Linux

Prebuilt binaries for amd64 and arm64 are attached to every [release](https://github.com/VadimKalaskin/lore/releases).
Download, verify and put `lore` on your `PATH`:

```bash
VERSION=$(curl -fsSL https://api.github.com/repos/VadimKalaskin/lore/releases/latest | grep -m1 '"tag_name"' | cut -d'"' -f4)
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
FILE="lore_${VERSION#v}_linux_${ARCH}.tar.gz"
cd "$(mktemp -d)"
curl -fsSLO "https://github.com/VadimKalaskin/lore/releases/download/${VERSION}/${FILE}"
curl -fsSL "https://github.com/VadimKalaskin/lore/releases/download/${VERSION}/checksums.txt" | grep " ${FILE}\$" | sha256sum -c -
mkdir -p ~/.local/bin && tar -xzf "$FILE" -C ~/.local/bin lore
lore --version               # if not found: export PATH="$HOME/.local/bin:$PATH" in your shell profile
```

Then follow steps 2–4 above with `lore install systemd`, which sets up systemd **user** units for the daemon,
the 10-minute sync and the nightly backup. Docker must be usable without `sudo`
(`sudo usermod -aG docker "$USER"`, then log in again). On a server, run `loginctl enable-linger "$USER"` so the
daemon keeps running while you are logged out. To update, repeat the download and run
`lore migrate && systemctl --user restart lore.service`. Details: [docs/linux.md](docs/linux.md).

Prefer containers? The same release is published as `ghcr.io/vadimkalaskin/lore`, see [docs/docker.md](docs/docker.md).

### Try it with demo data first

The demo is a fictional company, Acme, with a Go API, a web app and a mobile app. Its knowledge graph has
conventions, decisions (one already superseded), a breaking API change, promises and drafts in the inbox:

```bash
lore demo seed               # refuses to touch a database with your own data unless --force
lore serve                   # if the daemon isn't running yet
lore search "how do I fetch the next page of invoices" --project acme-web
lore conventions --project /demo/acme-api/services/billing/invoice.go
lore demo reset              # removes demo nodes only
```

### Other ways to run it

- **Everything in Docker** (daemon + PostgreSQL + optional Ollama): [docs/docker.md](docs/docker.md)
- **Linux** with systemd user units: [docs/linux.md](docs/linux.md)
- **From source:** `git clone` → `make build` → `bin/lore` (Go and Node 22.12+ required)

## Architecture

```mermaid
flowchart LR
  subgraph clients[Agents and you]
    CC[Claude Code<br/>hooks + MCP]
    OT[Cursor / Codex /<br/>any MCP client]
    UI[Web UI]
    CLI[lore CLI]
  end
  subgraph daemon["lore serve (one Go binary, 127.0.0.1:7777)"]
    MCP[MCP]
    REST[REST + embedded UI]
    W[Workers: embeddings,<br/>git sync, extraction]
  end
  PG[(PostgreSQL 17<br/>+ pgvector)]
  OL[Ollama bge-m3<br/>optional]
  LLM[Extractor: claude -p /<br/>OpenAI-compatible / Anthropic]
  CC --> MCP
  OT --> MCP
  UI --> REST
  CLI --> PG
  MCP --> PG
  REST --> PG
  W --> PG
  W --> OL
  W --> LLM
```

The daemon runs natively, not in Docker, because it reads your repositories and `~/.claude`. Only PostgreSQL
needs Docker. It listens on loopback only and rejects requests with a non-loopback `Host` or `Origin`.
The threat model is in [SECURITY.md](SECURITY.md).

## How it compares

Rough positioning, not a feature checklist:

| | Focus |
|---|---|
| **lore** | Curated *engineering* knowledge for coding agents: typed decisions and conventions, supersede history, path-scoped rules, cross-project change impact, human review of everything an LLM extracts |
| claude-mem | Automatic capture and compression of Claude Code session observations, semantic recall |
| mem0 | General memory layer for LLM apps: extracts facts about users and conversations into vector/graph stores |
| Zep / Graphiti | Temporal knowledge graph for agent memory, built from conversations and business data |
| Basic Memory | Markdown notes as a knowledge base over MCP, Obsidian-friendly |

They can be combined. A common setup is lore for decisions and rules, and a session-memory tool for
"what did we do yesterday".

## Search quality

The repository ships a golden set of 37 RU/EN queries over the demo data ([eval/](eval/)):

| Mode | recall@5 | MRR@10 |
|---|---|---|
| Hybrid (FTS + bge-m3) | 0.97 | 0.91 |
| Full-text only (no Ollama) | 0.92 | 0.79 |

Run it yourself with `lore eval` against a database seeded with `lore demo seed`.

## Documentation

- [docs/operations.md](docs/operations.md): configuration, CLI tour, ingestion, background services, updates,
  backup/restore, Obsidian export, uninstall
- [docs/providers.md](docs/providers.md): choosing a model provider (Claude, OpenAI, free NVIDIA/Gemini/OpenRouter, local)
- [docs/extractors.md](docs/extractors.md): draft extraction
- [docs/reviewer.md](docs/reviewer.md): the LLM inbox reviewer (suggest / auto modes, `lore review eval`)
- [docs/clients.md](docs/clients.md): Cursor, Codex and other MCP clients
- [docs/docker.md](docs/docker.md) · [docs/linux.md](docs/linux.md)
- [docs/api.md](docs/api.md): REST API used by the web UI
- [docs/adr/](docs/adr/): architecture decisions

## Status

lore is a personal project, used daily by its author and shared as is. It's pre-1.0: the MCP tools and REST
fields are kept stable, and any breaking change is listed in the [CHANGELOG](CHANGELOG.md). Issues and PRs are
welcome ([CONTRIBUTING.md](CONTRIBUTING.md)), but there are no support guarantees.

No telemetry. Your knowledge base never leaves your machine, unless you configure a third-party LLM provider for
extraction.

## License

[MIT](LICENSE) © Vadim Kalaskin
