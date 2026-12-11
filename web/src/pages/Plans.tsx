import { useEffect, useState } from 'react';
import { api, type CommitmentBoard, type PlanBoard, type PlanCard } from '../api';
import { Empty, ErrorBox, Link, ProjectSelect, Spinner, fmtDate, setParams, toApiError, toast, useApi } from '../lib';
import { NODES_CHANGED, openQuickAdd } from '../components/QuickAdd';
import { PromisesView } from './Promises';

const LABELS: Record<string, string> = { idea: 'Idea', active: 'Active', paused: 'Paused', done: 'Done', dropped: 'Dropped' };

/** Plans screen: the kanban and the Promises tab (?tab=promises). */
export function PlansPage({ params }: { params: URLSearchParams }) {
  const tab = params.get('tab') === 'promises' ? 'promises' : 'plans';
  const overdue = useApi<CommitmentBoard>('/commitments', { status: 'overdue', limit: 1 });
  useEffect(() => {
    window.addEventListener(NODES_CHANGED, overdue.reload);
    return () => window.removeEventListener(NODES_CHANGED, overdue.reload);
  }, [overdue.reload]);
  const project = params.get('project') ?? '';
  const tabHref = (t: string) => {
    const p = new URLSearchParams();
    if (project) p.set('project', project);
    if (t === 'promises') p.set('tab', t);
    const q = p.toString();
    return `/plans${q ? `?${q}` : ''}`;
  };
  return (
    <div className="page">
      <div className="page-head">
        <h1>Plans</h1>
        <span className="sub">
          {tab === 'plans' ? 'by plan_status · drag a card to move it' : 'what I promised and what I was promised'}
        </span>
      </div>
      <div className="tabs" role="tablist">
        <Link href={tabHref('plans')} className={tab === 'plans' ? 'active' : ''}>Plans</Link>
        <Link href={tabHref('promises')} className={tab === 'promises' ? 'active' : ''}>
          Promises
          {overdue.data && overdue.data.overdue > 0 && (
            <span className="count err" title="overdue">{overdue.data.overdue}</span>
          )}
        </Link>
      </div>
      {tab === 'plans' ? <Kanban params={params} /> : <PromisesView params={params} />}
    </div>
  );
}

function Kanban({ params }: { params: URLSearchParams }) {
  const project = params.get('project') ?? '';
  const inactive = params.get('include_inactive') === 'true';
  const res = useApi<PlanBoard>('/plans', { project, include_inactive: inactive || undefined });
  const [dropCol, setDropCol] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  useEffect(() => {
    window.addEventListener(NODES_CHANGED, res.reload);
    return () => window.removeEventListener(NODES_CHANGED, res.reload);
  }, [res.reload]);

  /** PATCHes a plan with optimistic concurrency and refreshes the board. */
  const patch = async (card: PlanCard, attrs: Record<string, unknown>, reason: string) => {
    setBusy(card.id);
    try {
      await api.patch(`/nodes/${card.id}`, { patch: { attrs }, reason, expected_version: card.version });
      res.reload();
    } catch (e) {
      const err = toApiError(e);
      toast(err.body.code === 'version_conflict' ? 'The plan changed meanwhile; reloaded the board.' : err.message, 'err');
      res.reload();
    } finally {
      setBusy(null);
    }
  };

  const move = (card: PlanCard, from: string, to: string) => {
    if (from !== to) patch(card, { plan_status: to }, `kanban: ${from} → ${to}`);
  };

  const toggleStep = (card: PlanCard, i: number) => {
    const steps = card.steps.map((s, j) => (j === i ? { ...s, done: !s.done } : s));
    patch(card, { steps }, `kanban: step ${i + 1} ${steps[i].done ? 'done' : 'reopened'}`);
  };

  const total = res.data?.columns.reduce((n, c) => n + c.plans.length, 0) ?? 0;
  return (
    <>
      <div className="toolbar">
        <ProjectSelect value={project} onChange={(v) => setParams({ project: v })} />
        <label className="check">
          <input type="checkbox" checked={inactive} onChange={(e) => setParams({ include_inactive: (e.target as HTMLInputElement).checked })} />
          superseded / archived
        </label>
        <span className="muted small">{total} plan{total === 1 ? '' : 's'}</span>
        {res.loading && <Spinner />}
        <span className="spacer" />
        <button className="btn primary small" onClick={() => openQuickAdd('plan')}>+ Plan</button>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {res.data && total === 0 && (
        <Empty>
          No plans yet. Press <kbd>n</kbd> to add one, run <code>lore plan add "…" --step "…"</code>, or let agents use{' '}
          <code>lore_remember</code> kind=plan.
        </Empty>
      )}
      {res.data && (
        <div className="kanban">
          {res.data.columns.map((col) => (
            <div
              key={col.plan_status}
              className={`col ${dropCol === col.plan_status ? 'drop' : ''}`}
              onDragOver={(e) => {
                e.preventDefault();
                setDropCol(col.plan_status);
              }}
              onDragLeave={() => setDropCol(null)}
              onDrop={(e) => {
                e.preventDefault();
                setDropCol(null);
                const raw = e.dataTransfer?.getData('application/json');
                if (!raw) return;
                const { id, from } = JSON.parse(raw) as { id: string; from: string };
                const card = res.data!.columns.flatMap((c) => c.plans).find((p) => p.id === id);
                if (card) move(card, from, col.plan_status);
              }}
            >
              <h2>
                <span>{LABELS[col.plan_status] ?? col.plan_status}</span>
                <span>{col.plans.length}{col.truncated ? '+' : ''}</span>
              </h2>
              {col.plans.map((p) => (
                <div
                  key={p.id}
                  className="plan-card"
                  draggable
                  style={{ opacity: busy === p.id ? 0.5 : 1 }}
                  onDragStart={(e) => e.dataTransfer?.setData('application/json', JSON.stringify({ id: p.id, from: col.plan_status }))}
                >
                  <div className="title">
                    <Link href={`/node/${p.id}`}>{p.title}</Link>
                  </div>
                  <div className="small muted">
                    {p.project ?? 'global'}
                    {p.component ? ` / ${p.component}` : ''}
                    {p.status !== 'active' ? ` · ${p.status}` : ''}
                  </div>
                  {p.goal && <div className="small">{p.goal}</div>}
                  {p.steps_total > 0 && (
                    <>
                      <div className="progress" title={`${p.steps_done}/${p.steps_total}`}>
                        <i style={{ width: `${Math.round(p.progress * 100)}%` }} />
                      </div>
                      <ul className="steps">
                        {p.steps.map((s, i) => (
                          <li key={i} className={s.done ? 'done' : ''}>
                            <input type="checkbox" checked={s.done} disabled={busy === p.id || p.status !== 'active'} onChange={() => toggleStep(p, i)} aria-label={s.text} />
                            <span>{s.text}</span>
                          </li>
                        ))}
                      </ul>
                    </>
                  )}
                  <div className="row small" style={{ marginTop: '6px' }}>
                    {p.due && <span className={p.overdue ? 'overdue' : 'muted'}>due {fmtDate(p.due)}{p.overdue ? ' · overdue' : ''}</span>}
                    <span className="spacer" />
                    <select
                      className="input"
                      style={{ minHeight: '24px', padding: '0 4px', fontSize: '12px' }}
                      value={col.plan_status}
                      disabled={busy === p.id || p.status !== 'active'}
                      aria-label="Move to column"
                      onChange={(e) => move(p, col.plan_status, (e.target as HTMLSelectElement).value)}
                    >
                      {res.data!.columns.map((c) => (
                        <option key={c.plan_status} value={c.plan_status}>{LABELS[c.plan_status] ?? c.plan_status}</option>
                      ))}
                    </select>
                  </div>
                  {p.depends_on.length > 0 && (
                    <div className="small muted" style={{ marginTop: '4px' }}>
                      depends on:{' '}
                      {p.depends_on.map((d, i) => (
                        <>
                          {i > 0 && ', '}
                          <Link key={d.id} href={`/node/${d.id}`}>{d.title}</Link>
                        </>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          ))}
        </div>
      )}
    </>
  );
}
