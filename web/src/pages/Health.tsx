import type { ReactNode } from 'react';
import { type HealthReport, sectionError } from '../api';
import { ErrorBox, KindBadge, Link, Spinner, ago, fmtTime, useApi } from '../lib';

const STATUS_ORDER = ['active', 'draft', 'superseded', 'archived', 'rejected'];

function Section(props: { title: string; value: unknown; children: (v: never) => ReactNode }) {
  const err = sectionError(props.value);
  return (
    <div className="card pad">
      <h2>{props.title}</h2>
      {err ? <div className="error-box">{err.code}: {err.message}</div> : props.children(props.value as never)}
    </div>
  );
}

function state(s: unknown) {
  const v = String(s);
  const cls = v === 'ok' ? 'pill-ok' : v === 'unknown' || v === 'disabled' ? 'pill-warn' : 'pill-err';
  return <span className={cls}>{v}</span>;
}

// A probed component: its state, the probe's explanation and when it ran.
function probed(services: Record<string, string | number>, name: string) {
  const detail = services[`${name}_detail`];
  const at = services[`${name}_checked_at`];
  const v = String(services[name]);
  return (
    <>
      {state(v)}
      {v === 'unknown' && <div className="muted small">checking…</div>}
      {detail && <div className="muted small">{String(detail)}</div>}
      {at && <div className="muted small">checked {ago(String(at))}</div>}
    </>
  );
}

export function HealthPage(_: { params: URLSearchParams }) {
  const res = useApi<HealthReport>('/health/report');
  const r = res.data;
  return (
    <div className="page">
      <div className="page-head">
        <h1>Health</h1>
        {r && <span className="sub">generated {fmtTime(r.generated_at)}</span>}
        <button className="btn small" onClick={res.reload}>Refresh</button>
        {res.loading && <Spinner />}
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {r && (
        <div className="grid cols-3">
          <div className="card pad">
            <h2>Services</h2>
            <dl className="kv">
              <dt>database</dt><dd>{state(r.services.db)}</dd>
              <dt>ollama</dt><dd>{probed(r.services, 'ollama')}</dd>
              <dt>extractor</dt><dd>{probed(r.services, 'extractor')}</dd>
              <dt>reviewer</dt><dd>{probed(r.services, 'reviewer')}</dd>
              <dt>version</dt><dd>{r.services.version}</dd>
              <dt>uptime</dt><dd>{Math.round(Number(r.services.uptime_s) / 60)} min</dd>
            </dl>
          </div>

          <Section title="Embeddings" value={r.embeddings}>
            {(e: { pending: number; done: number; failed: number; oldest_pending_at: string | null }) => (
              <div className="row" style={{ gap: '20px' }}>
                <div><div className="stat">{e.done}</div><div className="stat-label">done</div></div>
                <div><div className={`stat ${e.pending ? 'pill-warn' : ''}`}>{e.pending}</div><div className="stat-label">pending{e.oldest_pending_at ? ` · oldest ${ago(e.oldest_pending_at)}` : ''}</div></div>
                <div><div className={`stat ${e.failed ? 'pill-err' : ''}`}>{e.failed}</div><div className="stat-label">failed</div></div>
              </div>
            )}
          </Section>

          <Section title="Promises" value={r.commitments}>
            {(c: { open: number; overdue: number }) => (
              <div className="row" style={{ gap: '20px' }}>
                <div>
                  <div className={`stat ${c.overdue ? 'pill-err' : ''}`}>{c.overdue}</div>
                  <div className="stat-label"><Link href="/plans?tab=promises">overdue</Link></div>
                </div>
                <div><div className="stat">{c.open}</div><div className="stat-label">open</div></div>
              </div>
            )}
          </Section>

          <Section title="Extractor budget" value={r.extractor_budget}>
            {(b: { used_today: number; daily_limit: number } | null) =>
              b ? (
                <>
                  <div className="stat">{b.used_today} / {b.daily_limit}</div>
                  <div className="progress"><i style={{ width: `${Math.min(100, (b.used_today / b.daily_limit) * 100)}%`, background: b.used_today >= b.daily_limit ? 'var(--err)' : 'var(--ok)' }} /></div>
                  <div className="stat-label">LLM extractions today</div>
                </>
              ) : (
                <div className="muted">No extractor configured.</div>
              )
            }
          </Section>

          <Section title="Inbox reviewer" value={r.reviewer}>
            {(v: { type: string; model: string; mode: string; auto_threshold: number; used_today: number; daily_limit: number; pending: Record<string, number> } | null) =>
              v ? (
                <>
                  <div className="stat">{v.used_today} / {v.daily_limit > 0 ? v.daily_limit : '∞'}</div>
                  {v.daily_limit > 0 && (
                    <div className="progress"><i style={{ width: `${Math.min(100, (v.used_today / v.daily_limit) * 100)}%`, background: v.used_today >= v.daily_limit ? 'var(--err)' : 'var(--ok)' }} /></div>
                  )}
                  <div className="stat-label">
                    model calls today · {v.type} {v.model} · mode <strong>{v.mode}</strong>
                    {v.mode === 'auto' && <> (≥ {Math.round(v.auto_threshold * 100)}%)</>}
                  </div>
                  {Object.keys(v.pending).length > 0 && (
                    <div className="muted small" style={{ marginTop: '6px' }}>
                      open suggestions: {Object.entries(v.pending).map(([k, n]) => `${k} ${n}`).join(' · ')}{' '}
                      <Link href="/inbox">inbox</Link>
                    </div>
                  )}
                </>
              ) : (
                <div className="muted">Reviewer disabled (reviewer.type: noop).</div>
              )
            }
          </Section>

          <Section title="Nodes" value={r.counters}>
            {(c: { nodes: Record<string, Record<string, number>>; edges: Record<string, number>; drafts_pending: number }) => (
              <>
                <table className="data small">
                  <thead>
                    <tr>
                      <th>kind</th>
                      {STATUS_ORDER.map((s) => <th key={s} className="num">{s}</th>)}
                    </tr>
                  </thead>
                  <tbody>
                    {Object.keys(c.nodes).sort().map((k) => (
                      <tr key={k}>
                        <td><KindBadge kind={k} /></td>
                        {STATUS_ORDER.map((s) => <td key={s} className="num">{c.nodes[k][s] ?? ''}</td>)}
                      </tr>
                    ))}
                  </tbody>
                </table>
                <p className="small">
                  <Link href="/inbox">{c.drafts_pending} drafts pending review</Link>
                </p>
              </>
            )}
          </Section>

          <Section title="Edges" value={r.counters}>
            {(c: { edges: Record<string, number> }) => (
              <table className="data small">
                <tbody>
                  {Object.entries(c.edges).sort().map(([t, n]) => (
                    <tr key={t}><td>{t}</td><td className="num">{n}</td></tr>
                  ))}
                </tbody>
              </table>
            )}
          </Section>

          <Section title="Job queues" value={r.queues}>
            {(qs: { type: string; queued: number; running: number; failed: number; done_24h: number; oldest_queued_at: string | null; last_error: string | null }[]) =>
              qs.length ? (
                <table className="data small">
                  <thead>
                    <tr><th>type</th><th className="num">queued</th><th className="num">running</th><th className="num">failed</th><th className="num">done 24h</th></tr>
                  </thead>
                  <tbody>
                    {qs.map((q) => (
                      <tr key={q.type} title={q.last_error ?? ''}>
                        <td>
                          {q.type}
                          {q.oldest_queued_at && <div className="muted">oldest {ago(q.oldest_queued_at)}</div>}
                          {q.last_error && <div className="pill-err">{q.last_error.slice(0, 120)}</div>}
                        </td>
                        <td className="num">{q.queued}</td>
                        <td className="num">{q.running}</td>
                        <td className={`num ${q.failed ? 'pill-err' : ''}`}>{q.failed}</td>
                        <td className="num">{q.done_24h}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              ) : (
                <div className="muted">No jobs yet.</div>
              )
            }
          </Section>

          <Section title="Conflicts and contradictions" value={r.conflicts}>
            {(cf: { total: number; items: { category: string; key: string; level: string; project: string | null; nodes: { id: string; title: string }[] }[] }) => (
              <>
                {cf.total === 0 ? (
                  <div className="pill-ok">No convention conflicts.</div>
                ) : (
                  <ul className="edge-list small">
                    {cf.items.map((c, i) => (
                      <li key={i}>
                        <span className="pill-err">{c.category}/{c.key}</span> {c.project ?? 'global'} ({c.level}):{' '}
                        {c.nodes.map((n, j) => (
                          <>
                            {j > 0 && ' vs '}
                            <Link key={n.id} href={`/node/${n.id}`}>{n.title}</Link>
                          </>
                        ))}
                      </li>
                    ))}
                  </ul>
                )}
                {(() => {
                  const ct = r.contradictions;
                  const err = sectionError(ct);
                  if (err) return <div className="error-box">{err.message}</div>;
                  const v = ct as Exclude<HealthReport['contradictions'], { error: unknown }>;
                  return v.total === 0 ? (
                    <div className="pill-ok" style={{ marginTop: '6px' }}>No contradictions.</div>
                  ) : (
                    <ul className="edge-list small">
                      {v.items.map((c) => (
                        <li key={c.edge_id}>
                          <span className="pill-err">contradicts</span>
                          <Link href={`/node/${c.a.id}`}>{c.a.title}</Link> ↔ <Link href={`/node/${c.b.id}`}>{c.b.title}</Link>
                        </li>
                      ))}
                    </ul>
                  );
                })()}
              </>
            )}
          </Section>

          <Section title="Stale decisions" value={r.stale_decisions}>
            {(s: { total: number; stale_days: number; items: { id: string; title: string; project: string | null; age_days: number }[] }) =>
              s.total === 0 ? (
                <div className="pill-ok">No active decision is older than {s.stale_days} days.</div>
              ) : (
                <ul className="edge-list small">
                  {s.items.map((d) => (
                    <li key={d.id}>
                      <Link href={`/node/${d.id}`}>{d.title}</Link> <span className="muted">{d.project ?? 'global'} · {d.age_days} d</span>
                    </li>
                  ))}
                </ul>
              )
            }
          </Section>

          <div style={{ gridColumn: '1 / -1' }}>
            <Section title="Sync per repository" value={r.sync}>
              {(rows: { project: string; path: string; git: { cursor?: string; updated_at: string } | null; docs: { updated_at: string } | null; stale: boolean }[]) => (
                <table className="data small">
                  <thead>
                    <tr><th>project</th><th>path</th><th>git sync</th><th>cursor</th><th>docs changed</th><th /></tr>
                  </thead>
                  <tbody>
                    {rows.map((s) => (
                      <tr key={s.path}>
                        <td><Link href={`/graph?project=${s.project}`}>{s.project}</Link></td>
                        <td className="mono">{s.path}</td>
                        <td title={s.git?.updated_at}>{s.git ? ago(s.git.updated_at) : <span className="muted">never</span>}</td>
                        <td className="mono">{s.git?.cursor ?? ''}</td>
                        <td title={s.docs?.updated_at}>{s.docs ? ago(s.docs.updated_at) : <span className="muted">—</span>}</td>
                        <td>{s.stale ? <span className="pill-err">stale</span> : <span className="pill-ok">ok</span>}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </Section>
          </div>
        </div>
      )}
    </div>
  );
}
