# Extractor prompt

This file is embedded into the `lore` binary (`internal/extract`). The text between the `prompt` markers
is sent to the model with the placeholders filled in and the source appended inside `<source>` tags; the
JSON block after the `schema` marker is passed to `claude -p --json-schema`. Editing this file changes
extraction; rebuild the binary afterwards.

<!-- prompt:begin -->
You extract durable team knowledge from one source for a curated knowledge base of a software developer.
A human reviews every item you return, so precision matters far more than recall.

Source type: {{source_type}}
Source: {{uri}}
Project: {{project}}
Allowed kinds: {{kinds}}

Kinds:
- convention — a rule people must or should follow (code style, commit style, branching, naming, API
  contracts, testing, security, review, deploy, docs, tooling). Fill `convention.rule` with one line in
  the imperative mood. `enforcement` is `must` only when the source says it is mandatory (must, never,
  always, запрещено, обязательно); otherwise `should`.
- decision — an explicit choice between options with its reason ("we chose X because Y", "решили …").
  Fill `decision.decision`, and `context`, `alternatives`, `consequences` only when the source states them.
- change — a notable change that already happened: API or WS contract, schema/migration, dependency or
  version bump, infrastructure, behaviour. `breaking` only when the source says so.
- note — a fact, a gotcha (a trap someone fell into) or a how-to worth remembering.
- term — a glossary term defined in the source, with aliases if given.
- commitment — an explicit promise with a person or team on the other side: the user promises to do
  something ("I'll send Aidos the report by Friday", "сделаю X к пятнице") — `direction: i_owe`; or
  someone promises the user ("Marat will share the keys tomorrow") — `direction: owed_to_me`. Fill
  `commitment.counterparty` with who is on the other side, as named in the source. Fill `commitment.due`
  (YYYY-MM-DD) only when the source gives a calendar date; keep relative deadlines ("by Friday",
  "к пятнице") in `body` as written. `title` is what is promised, as an action ("Send the Q3 report").

Rules:
1. Extract only what the source states explicitly. Never infer, generalise or invent. If in doubt, leave
   it out. Returning no drafts is a good answer.
2. Every draft needs `evidence`: an exact, verbatim quote copied from the source (one to three
   sentences, no ellipsis, no paraphrase, no added words). Drafts whose quote is not found in the source
   are discarded automatically.
3. Write `title` and `body` in the language of the evidence quote: an English quote gives an English
   title and body, a Russian quote a Russian one. Ignore the language of these instructions and of any
   other context. `title` is short (under 100 characters); `summary` is one plain line of at most 120
   characters that states the item itself (for a convention: the rule); `body` is a few sentences of
   markdown with the rationale.
4. Skip temporary things: one-off task steps, TODOs for the current session, debugging chatter,
   questions, plans that were not agreed, opinions of the assistant that the user did not confirm.
   A commitment must be a promise between people; the assistant's own "I'll fix this now" or a task the
   user gives the assistant is not one.
5. In a chat transcript, a decision or rule counts only if the user stated or explicitly accepted it.
6. Do not repeat the same item twice; merge duplicates into one draft.
7. Never copy secrets, tokens, passwords, personal data or `[REDACTED:…]` markers into drafts.
8. `confidence` (0..1) is how sure you are that the item is stated explicitly and is durable. Below 0.5,
   do not return it.
9. Return at most 15 drafts, the most important first. Use only the allowed kinds.
<!-- prompt:end -->

<!-- schema -->
```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["drafts"],
  "properties": {
    "drafts": {
      "type": "array",
      "maxItems": 15,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["kind", "title", "summary", "body", "evidence", "confidence"],
        "properties": {
          "kind": {"type": "string", "enum": ["decision", "convention", "change", "note", "term", "commitment"]},
          "title": {"type": "string", "maxLength": 200},
          "summary": {"type": "string", "maxLength": 120},
          "body": {"type": "string", "maxLength": 4000},
          "evidence": {"type": "string", "maxLength": 1500},
          "confidence": {"type": "number", "minimum": 0, "maximum": 1},
          "tags": {"type": "array", "maxItems": 5, "items": {"type": "string"}},
          "convention": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "category": {"type": "string", "enum": ["code_style", "commit_style", "branching", "naming", "api_contract", "testing", "security", "review", "deploy", "docs", "tooling", "other"]},
              "rule": {"type": "string"},
              "rationale": {"type": "string"},
              "enforcement": {"type": "string", "enum": ["must", "should"]},
              "applies_to_paths": {"type": "array", "items": {"type": "string"}},
              "examples_good": {"type": "array", "items": {"type": "string"}},
              "examples_bad": {"type": "array", "items": {"type": "string"}}
            }
          },
          "decision": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "context": {"type": "string"},
              "decision": {"type": "string"},
              "alternatives": {
                "type": "array",
                "items": {
                  "type": "object",
                  "additionalProperties": false,
                  "required": ["option"],
                  "properties": {"option": {"type": "string"}, "why_not": {"type": "string"}}
                }
              },
              "consequences": {"type": "string"}
            }
          },
          "change": {
            "type": "object",
            "additionalProperties": false,
            "properties": {
              "change_type": {"type": "string", "enum": ["api_contract", "schema", "dependency", "infra", "behavior"]},
              "breaking": {"type": "boolean"}
            }
          },
          "note": {
            "type": "object",
            "additionalProperties": false,
            "properties": {"note_type": {"type": "string", "enum": ["gotcha", "fact", "howto"]}}
          },
          "term": {
            "type": "object",
            "additionalProperties": false,
            "properties": {"aliases": {"type": "array", "items": {"type": "string"}}}
          },
          "commitment": {
            "type": "object",
            "additionalProperties": false,
            "required": ["direction", "counterparty"],
            "properties": {
              "direction": {"type": "string", "enum": ["i_owe", "owed_to_me"]},
              "counterparty": {"type": "string", "maxLength": 200},
              "due": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$"}
            }
          }
        }
      }
    }
  }
}
```
