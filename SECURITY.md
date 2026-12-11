# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through
[GitHub Security Advisories](https://github.com/VadimKalaskin/lore/security/advisories/new).
Don't open a public issue. This is a personal project: I'll do my best to respond, but there is no SLA.

Only the latest release is supported.

## Threat model

lore is a **single-user, local** tool. The knowledge base may contain sensitive engineering context, so the
defaults are deliberately strict.

**What lore protects against**

- **Network exposure.** The daemon listens on loopback only (`127.0.0.1:7777`). The config loader rejects
  non-loopback listen addresses.
- **DNS rebinding and cross-site requests from the browser.** Every path (`/mcp`, `/api/v1/*`, UI) rejects
  requests whose `Host` or `Origin` header is not a loopback address with `403`. Writes require
  `Content-Type: application/json`, request bodies are size-limited and unknown fields are rejected.
- **Secrets leaking into the knowledge base.** Everything ingested from files, git or session transcripts goes
  through redaction (tokens, keys, passwords, connection strings) and a file denylist (`.env*`, `*.pem`,
  `*.key`, `id_rsa*`, service-account JSON, configurable). Session transcripts themselves are never stored:
  only their URI, hash and the extracted drafts.
- **LLM hallucinations becoming "facts".** Extracted items are drafts with a verbatim quote and become active
  only after human review.

**What lore does not protect against**

- **Other local processes and users on the same machine.** There is no authentication: anything that can reach
  `127.0.0.1:7777` can read and write the knowledge base. Don't run lore on shared hosts.
- **Tunnels and port forwarding.** Exposing the port through ngrok, SSH forwarding or a reverse proxy removes
  the loopback protection. Don't do it.
- **Containers.** Inside Docker the daemon must listen on all interfaces. That is allowed only through the
  `LORE_LISTEN_ALLOW_ANY=1` environment variable (never from the config file), and the bundled compose file
  publishes the port on the host's `127.0.0.1` only (ADR-0007).
- **Third-party LLM providers.** With a hosted extractor (`openai`, `anthropic` or a preset such as `nvidia`,
  `openrouter`, `gemini`, `groq`), redacted document and session text is sent to that provider. The same applies
  to the inbox reviewer: for every judged draft the provider receives the draft and its evidence quote, similar
  active nodes, the project's conventions, project slugs and past review decisions with their reasons. Free tiers
  in particular may log prompts or use them for training ([docs/providers.md](docs/providers.md)). Use
  `claude_cli` with your own subscription, a local server (`ollama`, `lmstudio`), or `type: noop`, if that's not
  acceptable. The reviewer never approves a draft on its own ([ADR-0009](docs/adr/0009-llm-reviewer.md)).
- **API keys** are read from the environment or from `~/.config/lore/env`, never from `config.yaml`. lore
  refuses an env file that other users can read and never logs or prints key values.
- **The database container.** The bundled Docker Compose file uses a fixed local password and publishes
  PostgreSQL on `127.0.0.1` only. Change it if your machine is reachable by others.

## Hardening tips

- Keep `listen` on `127.0.0.1`.
- Extend `secrets_denylist` in `~/.config/lore/config.yaml` for your own secret file patterns.
- Review drafts before approving them: the quote shows exactly what the model saw.
- Back up with `lore backup`. The dumps contain your whole knowledge base, so store them accordingly.
