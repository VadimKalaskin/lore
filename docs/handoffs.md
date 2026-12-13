# Agent handoffs

Use `lore_resolve` with a registered slug, an absolute working path or a Git
remote. For paths the longest registered root wins. If several projects match,
choose a slug explicitly. The resolver only reads local project metadata.

## Save and resume

Call `lore_checkpoint` with the project slug and a short session identifier.

```json
{
  "project": "backend",
  "agent": "session-7",
  "state": "open",
  "task": 42,
  "goal": "Fix stale cache entries",
  "progress": "Reproduced after a transaction rollback",
  "files": ["src/cache.go"],
  "next": "Move invalidation after commit"
}
```

Keep the returned ID and version. Include both on subsequent writes and
resend the complete checkpoint, including the same optional task number.
An outdated version fails. Read the current node with `lore_get` and reconcile
the changes before retrying. Use `checks` for test results and `lesson` for
a project-specific explanation. The optional `commits` array accepts lowercase
Git hashes or prefixes of at least seven characters. Unique matches among
active commits in the project add links. Earlier links stay in the graph.

File overlaps with open or blocked checkpoints updated in the last 24 hours
produce advisory warnings. Paths are compared case-insensitively. Coordinate
with the other session before editing. The warnings do not lock files.

Use `lore_resume` with a project and optional task number for up to 20 previews.
Open work becomes stale after one day, blocked work after seven days and
issues after 30 days. Completed work requires `include_completed`. Context
bundles include up to five recent checkpoints within the token budget.

## Find relevant work

With a project, `lore_search` recognizes an exact query such as `task:42`.
It returns nodes tagged with that task and their direct `relates_to` neighbors
in the same project. For free text, set `project_only` to include the selected
project and global knowledge. The default free-text search spans projects.
These filters aid retrieval. They do not provide access control.

Use `lore_lessons` to look for project experience and reviewed global lessons.
Adding a `proposal` creates a global draft for human review. Keep both the
query and proposal generic. Automated checks catch some sensitive strings
but cannot guarantee anonymity. Never include secrets or raw transcripts.
The current version of a shared lesson must have human approval to appear
in lesson results.

## Recovery and indexing

On an eligible active node, inspect the diff in History and select Restore.
This writes a new version with the previous content and keeps status and
links. A concurrent edit causes a version conflict. Managed nodes,
checkpoints, components and commitments are excluded.

The embedding worker prioritizes active nodes. Use `lore serve --embed-batch 2`
on constrained hosts. The default remains 16. Background Ollama requests
carry `X-Lore-Background: 1` so an optional proxy can prioritize interactive
traffic. The worker and interactive search maintain separate retry cooldowns.
