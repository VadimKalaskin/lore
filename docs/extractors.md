# Extractors

The extractor turns a redacted source (an imported document or a condensed Claude Code session) into
knowledge **drafts** that land in the review queue. All providers use the same embedded prompt and
JSON schema (`internal/extract/prompt.md`) and the same parsing and filtering (allowed kinds, minimum
confidence, verbatim evidence), so drafts look the same whichever model produced them.

## Providers

| `type`       | What it calls                                                      | Key                      |
|--------------|--------------------------------------------------------------------|--------------------------|
| `claude_cli` | `claude -p` (headless Claude Code, no tools/MCP/settings) — default | Claude Code login        |
| `openai`     | `POST {base_url}/chat/completions` (OpenAI, OpenRouter, Ollama, LM Studio, vLLM) | `$OPENAI_API_KEY`        |
| `anthropic`  | `POST {base_url}/v1/messages` (Anthropic Messages API)             | `$ANTHROPIC_API_KEY`     |
| `noop`       | nothing; ingestion keeps working without drafts                    | —                        |

Shorthands for popular OpenAI-compatible providers (`nvidia`, `openrouter`, `gemini`, `groq`, `deepseek`,
`mistral`, `ollama`, `lmstudio`) fill in the base URL and key variable for you; see
[providers.md](providers.md) for the full list, free options and privacy notes.

## Options

```yaml
extractor:
  type: openai              # claude_cli | openai | anthropic | noop
  model: gpt-4.1-mini       # required for openai/anthropic; claude_cli defaults to "sonnet"
  base_url: https://api.openai.com/v1   # openai default; anthropic default https://api.anthropic.com
  api_key_env: OPENAI_API_KEY           # name of the env var with the key (default per provider)
  timeout: 15m              # one extraction call, including the HTTP request
  min_session_turns: 6
  daily_limit: 30
```

- The API key is read from the environment variable named by `api_key_env` when `lore serve` (or
  `lore ingest`) starts. It is never stored in the config file, logged or printed by `lore doctor`. Services
  started by launchd or systemd do not see variables from your shell profile: put the key into
  `~/.config/lore/env` (`KEY=value` lines, `chmod 600`), which lore reads at startup; variables already set in
  the environment win.
- `openai` sends no `Authorization` header when the key is empty and `base_url` points at loopback
  (`localhost`, `127.0.0.1`, `::1`), which is what local Ollama and LM Studio expect. Hosted endpoints and
  `anthropic` always need a key; a missing key fails the extraction job with a clear error.
- `openai` asks for `response_format: {"type": "json_object"}`. If the server rejects it with HTTP 400,
  the call is retried once without it and JSON mode stays off for the rest of the process; the prompt
  asks for JSON in any case. `anthropic` gets the JSON instruction and the schema in the system prompt.
- Rate limits (429) and server errors (5xx) fail the call with a short error; the job queue retries it
  with backoff. Answers cut off by the output limit are reported as errors rather than parsed.
- Input longer than 120 000 characters is truncated, as with `claude_cli`.

## Examples

```yaml
# OpenRouter
extractor: { type: openai, model: anthropic/claude-sonnet-4.5, base_url: https://openrouter.ai/api/v1, api_key_env: OPENROUTER_API_KEY }

# Ollama (ollama pull qwen2.5:14b)
extractor: { type: openai, model: qwen2.5:14b, base_url: http://127.0.0.1:11434/v1, timeout: 30m }

# LM Studio
extractor: { type: openai, model: qwen2.5-14b-instruct, base_url: http://localhost:1234/v1 }

# Anthropic
extractor: { type: anthropic, model: claude-sonnet-4-5 }
```

Small local models often miss the "verbatim evidence" rule; such drafts are dropped by the filter, so
expect fewer drafts rather than wrong ones.

`lore doctor` shows the active extractor: for `claude_cli` it checks the binary, for API providers it
checks the model, the base URL and whether the key variable is set (without making an API call).
