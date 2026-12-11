# Inbox reviewer

The reviewer is a second LLM role next to the extractor ([extractors.md](extractors.md)). For every draft in
the review inbox it predicts what you would do — **approve**, **reject**, **merge** into an existing node,
**rescope** to another project, or leave it to you (**needs_human**) — with a confidence and a one- or
two-sentence reason in the draft's language. Suggestions never change the graph by themselves, and approve is
never applied automatically. Design and rationale: [ADR-0009](adr/0009-llm-reviewer.md).

## Configuration

```yaml
reviewer:
  type: claude_cli        # claude_cli (default) | openai | anthropic | nvidia | openrouter | gemini | groq |
                          # deepseek | mistral | ollama | lmstudio | noop (disabled); see providers.md
  model: opus             # claude_cli default; required for most API types (nvidia defaults to Nemotron 3 Ultra)
  # base_url: https://api.anthropic.com      # API types only (presets fill it in)
  # api_key_env: ANTHROPIC_API_KEY           # the key itself lives in the environment or ~/.config/lore/env
  timeout: 5m             # one model call
  daily_limit: 100        # model calls per local day; <= 0 = unlimited
  mode: suggest           # suggest (default) | auto
  auto_threshold: 0.9     # auto mode acts at or above this confidence
  auto_actions: [reject, merge, rescope]     # "approve" is rejected by config validation
```

The section is independent from `extractor:`: you can extract with a cheap model and review with a strong
one. The providers behave as described in [extractors.md](extractors.md) (`claude -p` runs without tools, MCP
servers, settings or a saved session; API keys come from the environment only and are never logged).

## What the model sees

For each draft:

- the draft: kind, scope (project or global), title, summary, body, attrs, tags, the extractor's confidence,
  the evidence quote and the source;
- the node an update draft would change, if any;
- up to 8 similar **active** nodes (hybrid search plus the inbox duplicate check) — merge targets must be one of
  these, of the draft's kind;
- the conventions in effect for the draft's project (resolved global → project, compact);
- the known project slugs (valid rescope targets);
- 12 of **your past decisions** on similar drafts (approved, rejected with your reason, merged into what),
  nearest by search, topped up with your latest decisions of each kind.

The instructions (`internal/reviewer/prompt.md`) spell out the standard: reject vague, obvious or one-off
statements, session chatter, claims the evidence does not support, personal data and secrets, and anything an
active node already covers (merge when the draft adds a useful detail); rescope global drafts whose rule
clearly belongs to one project; approve only durable, specific, correctly scoped knowledge; say
`needs_human` instead of guessing. Every suggestion records the `prompt_version` it was made with.

## Modes

**suggest** (default). `lore serve` judges drafts without a suggestion every 2 minutes, oldest first, within
`daily_limit`. You see the verdict on each inbox card and apply it yourself:

- Inbox: a coloured badge with verdict and confidence on each card, the reason and what accepting would do in
  the detail pane, `s` (or **Accept**) to apply it, **Dismiss** to hide it, a verdict filter, and **Accept
  confident ≥ threshold** to apply all reject / merge / rescope suggestions at or above `auto_threshold` at
  once (approve suggestions are applied only one card at a time).
- Terminal: `lore review` prints a `Reviewer:` line per draft and `y` accepts it.

**auto**. Everything above, plus the daemon applies suggestions whose verdict is in `auto_actions` and whose
confidence reaches `auto_threshold`, as the actor `reviewer:<model>`, with history reasons starting
`auto-review: `. Rescope only moves the draft; it stays in the inbox for you to approve. The inbox's
**Auto-review** button lists these actions with **Undo** (reopens a rejected draft, reverts a merge on its
target, moves a rescoped draft back; see `POST /api/v1/drafts/{id}/reopen` in [api.md](api.md)).

## Commands

```bash
lore review suggest [--limit 10] [--draft <id>] [--dry-run]   # judge now and print a table
lore review auto [--limit N]        # apply eligible suggestions once (works in suggest mode too; never approves)
lore review eval [--limit 60] [--since 90d] [--seed 1] [--json] # calibration, read-only
```

`suggest` uses the daily budget; `--dry-run` prints verdicts without storing them or touching the budget.
`--draft` re-judges one draft and replaces its suggestion.

## Calibrating with `lore review eval`

Before switching to `mode: auto`, measure the reviewer on your own history:

```bash
lore review eval --limit 60
```

It takes a balanced sample of closed drafts (about a third each approved, rejected and merged — fewer of a
class if you have few), and for each one asks the reviewer as if the draft had just arrived: the draft as it
was proposed, similar nodes as they were then, and only decisions made before it as examples. Nothing is
written: no suggestions, no budget counter; it even works on a database that has not run migration 00005.
Each draft costs one model call.

The report has:

- a confusion matrix (your decision × predicted verdict, plus `needs_human` and `error`) with recall per row;
- accuracy, coverage (share of decisive verdicts) and precision per predicted verdict;
- for reject, merge and reject+merge at confidence 0.7 / 0.8 / 0.9 / 0.95: how many drafts auto mode would
  have closed, how many of those you closed too (for reject+merge a merge-vs-reject mix-up still counts as
  correctly closed), the precision, and **WRONG(APPROVED)** — drafts you approved that auto mode would have
  thrown away.

Pick the lowest threshold where WRONG(APPROVED) is 0 and precision is acceptable, and keep in auto_actions only
the verdicts that are reliable at it. On the author's database `opus` rarely reported 0.9 or more; 0.85 kept
reject and merge at 8/8 with no approved draft lost (details in [ADR-0009](adr/0009-llm-reviewer.md)), so
expect to lower the default once your own numbers agree. Rescope cannot be measured this way (past
decisions have no rescope label); leave it out of auto_actions until you have watched it in suggest mode. Re-run the eval after changing the model or the prompt. With `--json`
the full cases (verdict, confidence, reason per draft) are printed for closer inspection.

## Privacy

With `claude_cli` the reviewer runs on your Claude subscription like the extractor. With `openai` or
`anthropic` the provider receives, for every judged draft: the draft text and evidence quote, the titles and
bodies of similar active nodes, the conventions of the project, project slugs and the text and reasons of past
review decisions. All of it is already-redacted knowledge from your graph, but it leaves your machine. Use
`claude_cli`, a local OpenAI-compatible server, or `type: noop` if that is not acceptable. See
[SECURITY.md](../SECURITY.md).
