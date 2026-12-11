import { useState } from 'react';
import type { Matrix, MatrixCell, MatrixItem } from '../api';
import { Chips, ErrorBox, Link, Modal, Spinner, listParam, setParams, useApi } from '../lib';

const STATE_MARK: Record<MatrixItem['state'], string> = {
  own: '',
  inherited: '',
  overrides: '↑ overrides global',
  overridden: 'overridden',
  component: '',
  conditional: '',
};

function Item({ it }: { it: MatrixItem }) {
  const title = [
    it.rule,
    `${it.enforcement} · ${it.level} · ${it.state}`,
    it.key ? `key: ${it.key}` : '',
    it.applies_to_paths?.length ? `only for ${it.applies_to_paths.join(', ')}` : '',
    it.component ? `component ${it.component}` : '',
  ].filter(Boolean).join('\n');
  return (
    <Link href={`/node/${it.id}`} className={`mx-item ${it.state}`} title={title}>
      <span className={`enf ${it.enforcement}`}>{it.enforcement === 'must' ? 'MUST' : 'should'}</span>
      {it.rule.length > 90 ? it.rule.slice(0, 89) + '…' : it.rule}
      {STATE_MARK[it.state] && <span className="mx-tag">{STATE_MARK[it.state]}</span>}
      {it.component && <span className="mx-tag">[{it.component}]</span>}
      {it.applies_to_paths?.length ? <span className="mx-tag">({it.applies_to_paths.join(', ')})</span> : null}
    </Link>
  );
}

function Cell({ cell, showInherited, project, category, onOpen }: {
  cell?: MatrixCell; showInherited: boolean; project: string | null; category: string; onOpen: (p: string, c: string) => void;
}) {
  if (!cell) return <td />;
  const inherited = cell.items.filter((i) => i.state === 'inherited');
  const rest = cell.items.filter((i) => i.state !== 'inherited');
  return (
    <td className={cell.conflict ? 'conflict' : ''}>
      {cell.conflict && (
        <div className="pill-err small" title={cell.conflicts.map((c) => `${c.key} at ${c.level}: ${c.ids.length} rules`).join('\n')}>
          ⚠ conflict: {cell.conflicts.map((c) => c.key).join(', ')}
        </div>
      )}
      {rest.map((it) => (
        <Item key={it.id} it={it} />
      ))}
      {inherited.length > 0 &&
        (showInherited ? (
          inherited.map((it) => <Item key={it.id} it={it} />)
        ) : (
          <span className="mx-inherited" title={inherited.map((i) => `${i.enforcement}: ${i.rule}`).join('\n')}>
            ↓ {inherited.length} inherited
          </span>
        ))}
      {project && (
        <div>
          <button className="btn ghost small mx-tag" onClick={() => onOpen(project, category)} title="Resolved conventions for this cell">
            details
          </button>
        </div>
      )}
    </td>
  );
}

export function ConventionsPage({ params }: { params: URLSearchParams }) {
  const enforcement = params.get('enforcement') ?? '';
  const projects = listParam(params, 'projects');
  const showInherited = params.get('inherited') === 'true';
  const hideEmpty = params.get('empty') !== 'true';
  const res = useApi<Matrix>('/conventions/matrix', { enforcement, projects });
  const [hideCats, setHideCats] = useState(true);
  const [open, setOpen] = useState<{ project: string; category: string } | null>(null);
  const m = res.data;
  const usedCats = m ? m.categories.filter((c) => m.rows.some((r) => r.cells[c])) : [];
  const cats = m ? (hideCats ? usedCats : m.categories) : [];
  const rows = m
    ? m.rows.filter((r) => !hideEmpty || r.project === null || Object.values(r.cells).some((c) => c.items.some((i) => i.state !== 'inherited')))
    : [];
  return (
    <div className="page">
      <div className="page-head">
        <h1>Conventions</h1>
        <span className="sub">resolved at each project root: global → project → component → path</span>
        {m && (
          <span className={m.conflict_count ? 'pill-err' : 'pill-ok'}>
            {m.conflict_count ? `${m.conflict_count} conflict${m.conflict_count > 1 ? 's' : ''}` : 'no conflicts'}
          </span>
        )}
        {res.loading && <Spinner />}
      </div>
      <div className="toolbar">
        <select className="input" value={enforcement} onChange={(e) => setParams({ enforcement: (e.target as HTMLSelectElement).value })} aria-label="Enforcement">
          <option value="">must + should</option>
          <option value="must">must only</option>
          <option value="should">should only</option>
        </select>
        <label className="check">
          <input type="checkbox" checked={showInherited} onChange={(e) => setParams({ inherited: (e.target as HTMLInputElement).checked })} />
          list inherited rules
        </label>
        <label className="check">
          <input type="checkbox" checked={!hideEmpty} onChange={(e) => setParams({ empty: (e.target as HTMLInputElement).checked })} />
          projects without own rules
        </label>
        <label className="check">
          <input type="checkbox" checked={!hideCats} onChange={(e) => setHideCats(!(e.target as HTMLInputElement).checked)} />
          empty categories
        </label>
        {projects.length > 0 && <Chips options={projects} value={projects} onChange={(v) => setParams({ projects: v })} label="Projects" />}
      </div>
      <div className="legend" style={{ marginBottom: '8px' }}>
        <span><b className="pill-err">MUST</b>/should enforcement</span>
        <span className="muted">grey = inherited from global</span>
        <span style={{ textDecoration: 'line-through' }} className="muted">struck = overridden here</span>
        <span>↑ = overrides a global rule</span>
        <span>[path] = component only · (globs) = conditional</span>
        <span className="pill-err">red cell = conflict (same key, same level)</span>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {m && (
        <div className="matrix-wrap">
          <table className="matrix">
            <thead>
              <tr>
                <th>Project</th>
                {cats.map((c) => (
                  <th key={c}>{c}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.project_id ?? 'global'}>
                  <th>
                    {r.project ? (
                      <Link href={`/graph?project=${r.project}&kinds=project,component,convention`}>{r.project}</Link>
                    ) : (
                      <span>global</span>
                    )}
                  </th>
                  {cats.map((c) => (
                    <Cell key={c} cell={r.cells[c]} showInherited={showInherited} project={r.project} category={c} onOpen={(p, cat) => setOpen({ project: p, category: cat })} />
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {open && <CellModal {...open} onClose={() => setOpen(null)} />}
      {m && (
        <p className="muted small">
          {rows.length} rows shown of {m.rows.length}. Rows of projects that only inherit global rules are hidden unless “projects without own rules” is on.
        </p>
      )}
    </div>
  );
}

interface ResolvedConventions {
  conventions: { id: string; title: string; rule: string; enforcement: string; level: string; key?: string; applies_to_paths?: string[]; conditional?: boolean; overrides?: string[]; rationale?: string }[];
  conflicts?: { key: string; level: string; ids: string[] }[];
}

/** Drill-down of one cell: lore_conventions for (project, category). */
function CellModal(props: { project: string; category: string; onClose: () => void }) {
  const res = useApi<ResolvedConventions>('/conventions', { project: props.project, category: props.category });
  return (
    <Modal title={`${props.project} · ${props.category}`} onClose={props.onClose} wide>
      <ErrorBox error={res.error} />
      {res.loading && <Spinner />}
      {res.data && (
        <table className="data">
          <thead>
            <tr>
              <th>Rule</th>
              <th>Enforcement</th>
              <th>Level</th>
              <th>Key</th>
            </tr>
          </thead>
          <tbody>
            {res.data.conventions.map((c) => (
              <tr key={c.id}>
                <td>
                  <Link href={`/node/${c.id}`}>{c.rule}</Link>
                  {c.rationale && <div className="muted small">{c.rationale}</div>}
                  {c.applies_to_paths?.length ? <div className="muted small">only for {c.applies_to_paths.join(', ')}</div> : null}
                  {c.overrides?.length ? <div className="muted small">overrides {c.overrides.length} less specific rule(s)</div> : null}
                </td>
                <td>{c.enforcement}</td>
                <td>{c.level}</td>
                <td className="mono">{c.key ?? ''}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {res.data?.conflicts?.map((c) => (
        <div key={c.key} className="error-box">Conflict: key {c.key} has {c.ids.length} rules at {c.level} level.</div>
      ))}
    </Modal>
  );
}
