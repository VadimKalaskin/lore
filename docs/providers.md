# LLM providers

lore uses a language model in two places, configured separately:

- `extractor:` turns imported docs and Claude Code sessions into **drafts** ([extractors.md](extractors.md));
- `reviewer:` suggests a verdict for every draft in the inbox ([reviewer.md](reviewer.md)).

You can mix them, e.g. extract with a cheap or free model and review with a strong one. Everything else in lore
(storage, search, MCP, git and docs import) works without any model: set `type: noop` to turn a role off.

## Choosing a provider

| `type` | What it is | Cost | Key variable | Your data |
|---|---|---|---|---|
| `claude_cli` (default) | `claude -p`, headless Claude Code | your Claude subscription | — (Claude Code login) | Anthropic, under your Claude plan terms |
| `openai` | OpenAI, or any OpenAI-compatible URL via `base_url` | paid per token | `OPENAI_API_KEY` | OpenAI API terms (not used for training by default) |
| `anthropic` | Anthropic Messages API | paid per token | `ANTHROPIC_API_KEY` | Anthropic API terms |
| `nvidia` | [build.nvidia.com](https://build.nvidia.com), Nemotron and other open models | **free** trial tier, rate-limited | `NVIDIA_API_KEY` | free tier is for prototyping; prompts may be logged |
| `openrouter` | [OpenRouter](https://openrouter.ai), hundreds of models, many with a `:free` variant | free (`:free`) or paid | `OPENROUTER_API_KEY` | depends on the model; `:free` providers may log and train on prompts |
| `gemini` | Google AI Studio, OpenAI-compatible endpoint | **free** tier, rate-limited; paid tier | `GEMINI_API_KEY` | free tier prompts may be used to improve Google products |
| `groq` | [Groq](https://console.groq.com), fast open models | free tier, rate-limited | `GROQ_API_KEY` | Groq terms |
| `deepseek` | DeepSeek API | cheap, paid | `DEEPSEEK_API_KEY` | DeepSeek terms |
| `mistral` | Mistral La Plateforme | free experiment tier; paid | `MISTRAL_API_KEY` | Mistral terms |
| `ollama` | local [Ollama](https://ollama.com) | free, runs on your machine | — | **never leaves your machine** |
| `lmstudio` | local [LM Studio](https://lmstudio.ai) server | free, runs on your machine | — | **never leaves your machine** |

`nvidia` … `lmstudio` are shorthands: lore treats them as `type: openai` with the provider's `base_url` and key
variable filled in. You can still override `base_url` and `api_key_env`. Any other OpenAI-compatible server
(vLLM, llama.cpp, Together, Fireworks, a company gateway) works with `type: openai` and an explicit `base_url`.
Free tiers and model names change often: check the provider's page if a call fails with 404 or 429.

**Privacy.** Hosted providers receive the redacted text lore sends them: session excerpts and docs for the
extractor; the draft, similar nodes, project conventions and your past review decisions for the reviewer.
Secrets are redacted before anything is stored, but the rest of your knowledge does leave your machine. Free
tiers often log prompts or use them for training. For private or client code, prefer `claude_cli`, a paid API
with a no-training policy, or a local model. See [SECURITY.md](../SECURITY.md).

## Recipes

Keys are read from the environment, never from the config file. Services started by launchd or systemd do not
see variables exported in your shell profile, so put keys into `~/.config/lore/env` (next to `config.yaml`):
`KEY=value` lines, `#` comments allowed, mode `600` (lore refuses a file other users can read). lore loads it at
startup; a variable already set in the real environment wins. Restart the daemon after changing it.

```bash
mkdir -p ~/.config/lore && echo 'NVIDIA_API_KEY=nvapi-...' >> ~/.config/lore/env && chmod 600 ~/.config/lore/env
```

```yaml
# Free: NVIDIA Nemotron 3 Ultra (default model of the nvidia preset)
reviewer:
  type: nvidia                 # export NVIDIA_API_KEY=...

# Free via OpenRouter
reviewer:
  type: openrouter
  model: nvidia/nemotron-3-ultra-550b-a55b:free

# Free tier of Google Gemini
extractor:
  type: gemini
  model: gemini-3.8-flash

# OpenAI
reviewer:
  type: openai
  model: gpt-6.2-sol
extractor:
  type: openai
  model: gpt-6-luna            # cheap model for extraction

# Anthropic API
reviewer:
  type: anthropic
  model: claude-opus-4-5

# Fully local
extractor:
  type: ollama
  model: qwen3:14b             # ollama pull qwen3:14b
  timeout: 30m
```

Reasoning models (Nemotron, DeepSeek-R1, Qwen3) may print a `<think>…</think>` block before the answer; lore
strips it and reads the JSON that follows.

## Which model is good enough?

For the **reviewer**, measure instead of guessing. `lore review eval` replays a model on your own past
decisions without writing anything, so you can compare providers on the same sample:

```bash
lore review eval --limit 60 --json > opus.json
LORE_CONFIG=~/.config/lore/nvidia.yaml lore review eval --limit 60 --json > nemotron.json
```

Small local models (under ~14B parameters) tend to miss the extractor's "verbatim evidence" rule, which means
fewer drafts rather than wrong ones, and are noticeably weaker as reviewers. `lore doctor` shows the active
provider, model and base URL, and whether the key variable is set (without making an API call).
