# ADR-0009: LLM inbox reviewer

- Status: accepted

## Context

Extraction (ADR-0004) turns documents and Claude Code sessions into drafts with a verbatim evidence quote.
Every draft waits in the review inbox until a human approves, edits, rejects or merges it. On a real
installation the inbox is the bottleneck: one owner's database had about 13,000 nodes, of which about 6,000
were drafts closed by hand (about 4,300 approved, 1,700 rejected, 160 merged). Most decisions repeat the same
judgement: session chatter and duplicates are rejected, durable project rules are approved, near-duplicates
are merged into the existing node.

The principle stated in the README and SECURITY.md is that **an LLM never makes knowledge active without a
human**. Agents read active knowledge before they work; a wrong active convention silently changes how every
agent behaves, while a wrongly rejected draft only loses one item that can be reopened.

## Decision

Add a second, independent LLM role: the **reviewer**. It predicts the owner's decision on each draft and
stores it as a **suggestion**; it never approves.

1. **Config.** A `reviewer:` section independent from `extractor:` (`type` claude_cli | openai | anthropic |
   noop, default claude_cli; `model`, default `opus` for claude_cli, required for API types; `base_url`,
   `api_key_env`, `timeout`; `daily_limit`, default 100; `mode` suggest | auto, default suggest;
   `auto_threshold`, default 0.9; `auto_actions`, default `[reject, merge, rescope]`). Config validation
   rejects `approve` in `auto_actions`. Keys come only from the environment. The extractor and the reviewer
   share one small model-call layer (`internal/llm`).
2. **Context.** For each draft the reviewer gathers the draft (kind, title, summary, body, attrs, scope,
   evidence, source), up to 8 similar active nodes (hybrid search plus the inbox duplicate check), the
   conventions in effect for its project (resolved, compact), the known project slugs, and 12 past human
   decisions on similar drafts (nearest closed drafts by hybrid search, filled up with the latest decisions of
   each outcome). Labels come from the history reason (`review: approve…`, `review: reject…`,
   `review: merged into …`, `review: applied to …`), because a merge also closes the draft as `rejected`.
3. **Output.** Strict JSON validated against a schema: `verdict` ∈ {approve, reject, merge, rescope,
   needs_human}, `confidence` 0..1, a one- or two-sentence `reason` in the draft's language, an optional
   `patch` for approve, `merge_into` (must be one of the shown candidates of the same kind), `rescope_to` (a
   known slug or `global`). Anything invalid becomes `needs_human` with the parse error as the reason, so a
   broken answer can never be applied. The instructions live in `internal/reviewer/prompt.md` with a
   `prompt_version` stored on every suggestion.
4. **Storage.** Migration 00005 adds `review_suggestions` (one row per draft: verdict, confidence, reason,
   patch, merge_into, rescope_to, model, prompt_version, created/applied/dismissed timestamps, applied_by).
   A suggestion never changes a node by itself.
5. **Daemon.** `lore serve` (with workers, reviewer not noop) judges drafts without a suggestion every 2
   minutes, oldest first, within `daily_limit` (counter `review:count:<date>`). In `mode: auto` it applies
   suggestions whose verdict is in `auto_actions` and whose confidence reaches `auto_threshold`, through the
   existing review operations, as the actor `reviewer:<model>` with reasons prefixed `auto-review: `. Rescope
   only moves the draft; it stays in the inbox for a human to approve.
6. **Reversibility.** Every automatic action can be undone: `POST /api/v1/drafts/{id}/reopen` (and Undo in the
   inbox's auto-review history) reopens a rejected draft, reverts a merge on its target (content restored from
   the version before the merge, copied evidence edges removed) when the target has not changed since, and
   moves a rescoped draft back. Undo dismisses the suggestion so auto mode does not repeat it.
7. **Humans apply suggestions** in the inbox (`s`, per card; "Accept confident ≥ threshold" for reject, merge
   and rescope only), in `lore review` (`y`), or with `lore review auto` (one explicit run of the auto rules,
   still never approve). The REST apply endpoint may approve because a human clicked it.

### Why approve is never automatic

- The cost of errors is asymmetric. A wrong reject or merge hides one draft, is listed in the auto-review
  history and is undone with one click. A wrong approve puts an unreviewed claim into every agent's context
  until someone notices; nothing points at it.
- Approval is where the owner's knowledge enters the graph. Automating it would break the trust contract the
  project makes (README, SECURITY.md) and turn lore into one more unreviewed LLM memory.
- The evaluation below shows that approve predictions are the least reliable class (the model is lenient with
  plausible-looking but narrow or session-bound statements), while confident rejects and merges of chatter and
  duplicates are the most reliable.

### Calibration

`lore review eval` replays the reviewer on a balanced sample of closed drafts without writing anything (it
also works on a database without migration 00005): each draft is judged as it was proposed, with similar
nodes shown as they were at the draft's creation, and only decisions made before it as examples. It prints
the confusion matrix, accuracy per verdict, precision of reject and merge at confidence 0.7 / 0.8 / 0.9 /
0.95, the number of approved drafts each threshold would have closed, and coverage. `auto_threshold` should
be the lowest threshold whose reject/merge precision is acceptable and where no approved draft would have been
closed in the sample; re-run the eval after changing the prompt (`prompt_version`) or the model.

### First evaluation

`lore review eval --limit 60` against the owner's database (prompt `2026-12-11.1`, claude_cli `opus`, 20
approved, 20 rejected, 20 merged drafts out of a pool of 4,312 / 1,727 / 162; many of the historical
decisions were Claude-assisted triage sessions confirmed by the owner):

| human \ predicted | approve | reject | merge | rescope | needs_human |
|---|---:|---:|---:|---:|---:|
| approve | 15 | 4 | 1 | 0 | 0 |
| reject | 8 | 10 | 1 | 1 | 0 |
| merge | 5 | 4 | 11 | 0 | 0 |

Accuracy 0.60; precision approve 0.54, reject 0.56, merge 0.85. For auto mode only confident closing
verdicts matter (reject and merge both close a draft the owner closed):

| confidence ≥ | reject+merge predicted | owner closed too | precision | owner approved |
|---|---:|---:|---:|---:|
| 0.70 | 24 | 23 | 0.96 | 1 |
| 0.80 | 13 | 12 | 0.92 | 1 |
| 0.85 | 8 | 8 | 1.00 | 0 |
| 0.90 | 1 | 1 | 1.00 | 0 |

Approve predictions are the least reliable class (8 of 20 rejected drafts were predicted approve), which
confirms the decision above. Opus rarely reports 0.9 or more, so the default threshold is safe but nearly
inert; 0.85 closed 20 % of the closable drafts in the sample with no approved draft lost. The sample is small
(the lower 95 % bound for 8/8 is about 0.68), so auto mode stays opt-in and should be re-measured on a fresh
seed before it is enabled.

## Consequences

- Reviewing a large inbox becomes "read the reason, press `s`" for most drafts; obvious chatter and duplicates
  can be cleared automatically once the owner trusts the numbers.
- Each judged draft costs one model call (bounded by `daily_limit`); with `claude_cli` that is the owner's
  Claude subscription. API providers receive the draft text, similar nodes, conventions and past decisions
  (SECURITY.md).
- Labels derived from history reasons depend on the reason formats of the review operations; they are now
  part of the contract (`service.ParseReviewReason`).
- Approve stays manual by design, even at high confidence.
