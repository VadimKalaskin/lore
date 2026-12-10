import { useEffect, useRef, useState } from 'preact/hooks';
import { KIND_COLORS, type Meta, type SearchResult } from '../api';
import { Chips, Empty, ErrorBox, KindBadge, Link, ProjectSelect, Spinner, StatusBadge, listParam, setParams, useApi } from '../lib';

const STATUSES = ['active', 'superseded', 'archived'];

export function SearchPage({ params }: { params: URLSearchParams }) {
  const query = params.get('q') ?? '';
  const project = params.get('project') ?? '';
  const projectOnly = params.get('project_only') === 'true';
  const kinds = listParam(params, 'kinds');
  const statuses = listParam(params, 'statuses');
  const limit = Number(params.get('limit') ?? 20);
  const [text, setText] = useState(query);
  const input = useRef<HTMLInputElement>(null);
  const meta = useApi<Meta>('/meta');

  useEffect(() => setText(query), [query]);
  useEffect(() => input.current?.focus(), []);

  const res = useApi<SearchResult>(query ? '/search' : null, {
    query, project, project_only: projectOnly || undefined, kinds, statuses, limit,
  });

  return (
    <div class="page">
      <div class="page-head">
        <h1>Search</h1>
        <span class="sub">hybrid full-text + vector search, Russian and English</span>
      </div>
      <form
        class="toolbar"
        onSubmit={(e) => {
          e.preventDefault();
          setParams({ q: text.trim() });
        }}
      >
        <input
          ref={input}
          class="input grow"
          type="search"
          placeholder="какие WS actions у ассистента · commit style · …"
          value={text}
          onInput={(e) => setText((e.target as HTMLInputElement).value)}
          aria-label="Search query"
        />
        <button class="btn primary" type="submit">Search</button>
      </form>
      <div class="toolbar">
        <ProjectSelect value={project} onChange={(v) => setParams({ project: v })} allLabel="Any project (no boost)" />
        <label class="check" title="Only nodes of this project and global ones; otherwise the project only boosts its nodes">
          <input type="checkbox" checked={projectOnly} disabled={!project} onChange={(e) => setParams({ project_only: (e.target as HTMLInputElement).checked })} />
          only this project + global
        </label>
        <select class="input" value={String(limit)} onChange={(e) => setParams({ limit: (e.target as HTMLSelectElement).value })} aria-label="Limit">
          {[10, 20, 50].map((n) => (
            <option key={n} value={n}>{n} results</option>
          ))}
        </select>
      </div>
      <div class="toolbar">
        <Chips label="Kind" options={meta.data?.kinds ?? []} value={kinds} colors={KIND_COLORS} onChange={(v) => setParams({ kinds: v })} />
      </div>
      <div class="toolbar">
        <Chips label="Status" options={STATUSES} value={statuses} onChange={(v) => setParams({ statuses: v })} />
        <span class="muted small">{statuses.length ? '' : '(active only)'}</span>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {res.data?.degraded && (
        <div class="warn-box" role="status">
          ⚠ Degraded: vector search is unavailable (Ollama down or slow), results are full-text only.
        </div>
      )}
      {!query ? (
        <Empty>Type a query. <kbd>/</kbd> opens this screen from anywhere.</Empty>
      ) : res.loading && !res.data ? (
        <Spinner label="Searching…" />
      ) : res.data && !res.data.results.length ? (
        <Empty>Nothing found for “{query}”.</Empty>
      ) : (
        res.data && (
          <div class="card">
            <table class="data">
              <thead>
                <tr>
                  <th>Kind</th>
                  <th>Title / snippet</th>
                  <th>Project</th>
                  <th class="num">Score</th>
                </tr>
              </thead>
              <tbody>
                {res.data.results.map((h) => (
                  <tr key={h.id}>
                    <td><KindBadge kind={h.kind} /></td>
                    <td>
                      <Link href={`/node/${h.id}`}>{h.title}</Link> <StatusBadge status={h.status} />
                      <div class="muted small">{h.snippet}</div>
                    </td>
                    <td class="small">{h.project ?? <span class="muted">global</span>}</td>
                    <td class="num small muted">{h.score.toFixed(4)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )
      )}
    </div>
  );
}
