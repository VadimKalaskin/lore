import { Fragment } from 'react';
import { useEffect, useState } from 'react';
import { api, type Diff, type EdgeView, type HistoryItem, type Node, type NodeView, type Page } from '../api';
import {
  ErrorBox, KindBadge, Link, Markdown, Modal, Spinner, StatusBadge, fmtTime, navigate, prettyValue, toApiError, toast, useApi,
} from '../lib';

const SERVICE_KINDS = ['commit', 'ticket', 'source', 'project'];

function DiffView({ id, version }: { id: string; version: number }) {
  const res = useApi<Diff>(`/nodes/${id}/diff`, { to: version });
  if (version <= 1) return <div className="muted small">Version 1 is the creation; nothing to compare.</div>;
  if (res.error) return <ErrorBox error={res.error} />;
  if (!res.data) return <Spinner />;
  const d = res.data;
  return (
    <div>
      <h3>Diff v{d.from} → v{d.to}</h3>
      {!d.fields.length && !d.attrs.length && !d.body_diff && <div className="muted small">No visible changes (metadata only).</div>}
      {(d.fields.length > 0 || d.attrs.length > 0) && (
        <table className="data small">
          <thead>
            <tr><th>field</th><th>before</th><th>after</th></tr>
          </thead>
          <tbody>
            {d.fields.map((f) => (
              <tr key={f.field}>
                <td>{f.field}</td>
                <td className="mono" style={{ color: 'var(--err)' }}>{prettyValue(f.before)}</td>
                <td className="mono" style={{ color: 'var(--ok)' }}>{prettyValue(f.after)}</td>
              </tr>
            ))}
            {d.attrs.map((a) => (
              <tr key={a.key}>
                <td>attrs.{a.key}</td>
                <td className="mono" style={{ color: 'var(--err)' }}>{prettyValue(a.before)}</td>
                <td className="mono" style={{ color: 'var(--ok)' }}>{prettyValue(a.after)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {d.body_diff && (
        <pre className="diff">
          {d.body_diff.split('\n').map((l, i) => (
            <span key={i} className={l.startsWith('@@') ? 'hunk' : l.startsWith('+') && !l.startsWith('+++') ? 'add' : l.startsWith('-') && !l.startsWith('---') ? 'del' : ''}>
              {l}
              {'\n'}
            </span>
          ))}
        </pre>
      )}
    </div>
  );
}

function EditModal({ node, onClose, onDone }: { node: Node; onClose: () => void; onDone: () => void }) {
  const [title, setTitle] = useState(node.title);
  const [summary, setSummary] = useState(node.summary);
  const [body, setBody] = useState(node.body);
  const [tags, setTags] = useState(node.tags.join(', '));
  const [attrs, setAttrs] = useState(JSON.stringify(node.attrs ?? {}, null, 2));
  const [reason, setReason] = useState('');
  const [err, setErr] = useState('');
  const save = async () => {
    const patch: Record<string, unknown> = {};
    if (title !== node.title) patch.title = title;
    if (node.kind !== 'convention' && summary !== node.summary) patch.summary = summary;
    if (body !== node.body) patch.body = body;
    const tagList = tags.split(',').map((t) => t.trim()).filter(Boolean);
    if (tagList.join(',') !== node.tags.join(',')) patch.tags = tagList;
    try {
      const next = JSON.parse(attrs || '{}') as Record<string, unknown>;
      const changed: Record<string, unknown> = {};
      for (const k of new Set([...Object.keys(node.attrs ?? {}), ...Object.keys(next)])) {
        if (JSON.stringify(node.attrs?.[k]) !== JSON.stringify(next[k])) changed[k] = k in next ? next[k] : null;
      }
      if (Object.keys(changed).length) patch.attrs = changed;
    } catch (e) {
      setErr(`attrs: ${(e as Error).message}`);
      return;
    }
    if (!Object.keys(patch).length) {
      setErr('Nothing changed.');
      return;
    }
    try {
      await api.patch(`/nodes/${node.id}`, { patch, reason: reason || 'edited in UI', expected_version: node.version });
      toast('Saved a new version.');
      onDone();
    } catch (e) {
      const ae = toApiError(e);
      setErr(ae.body.code === 'version_conflict' ? `${ae.message} Reload the page to see the latest version.` : ae.message);
    }
  };
  return (
    <Modal title={`Update ${node.kind}`} onClose={onClose} wide>
      <form className="form" onSubmit={(e) => (e.preventDefault(), save())}>
        <label>Title<input className="input" value={title} onChange={(e) => setTitle((e.target as HTMLInputElement).value)} /></label>
        {node.kind !== 'convention' && (
          <label>Summary (≤ 120 characters, empty = derived)<input className="input" maxLength={120} value={summary} onChange={(e) => setSummary((e.target as HTMLInputElement).value)} /></label>
        )}
        <label>Body (markdown)<textarea className="input" rows={10} value={body} onChange={(e) => setBody((e.target as HTMLTextAreaElement).value)} /></label>
        <label>Tags<input className="input" value={tags} onChange={(e) => setTags((e.target as HTMLInputElement).value)} /></label>
        <label>Attributes (JSON)<textarea className="input" rows={8} value={attrs} onChange={(e) => setAttrs((e.target as HTMLTextAreaElement).value)} /></label>
        <label>Reason (stored in history)<input className="input" value={reason} placeholder="edited in UI" onChange={(e) => setReason((e.target as HTMLInputElement).value)} /></label>
        {err && <div className="error-box">{err}</div>}
        <div className="actions">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn primary">Save version {node.version + 1}</button>
        </div>
      </form>
    </Modal>
  );
}

// Outgoing edges a replacement can inherit (belongs_to follows the project,
// supersedes is created by the operation, derived_from stays with evidence).
const CARRY_LINKS = ['affects', 'relates_to', 'depends_on', 'implements', 'contradicts'];

function SupersedeModal({ node, edges, onClose }: { node: Node; edges: EdgeView[]; onClose: () => void }) {
  const carry = edges.filter((e) => e.direction === 'out' && CARRY_LINKS.includes(e.type));
  const [keepLinks, setKeepLinks] = useState(true);
  const [title, setTitle] = useState(node.title);
  const [body, setBody] = useState(node.body);
  const [attrs, setAttrs] = useState(JSON.stringify(node.attrs ?? {}, null, 2));
  const [reason, setReason] = useState('');
  const [err, setErr] = useState('');
  const save = async () => {
    if (!reason.trim()) {
      setErr('A reason is required: why is the old node no longer valid?');
      return;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(attrs || '{}');
    } catch (e) {
      setErr(`attrs: ${(e as Error).message}`);
      return;
    }
    try {
      const r = await api.post<{ new_id: string }>(`/nodes/${node.id}:supersede`, {
        new: { title, body, attrs: parsed, links: keepLinks ? carry.map((e) => ({ type: e.type, to_id: e.to_id })) : [] },
        reason, expected_version: node.version,
      });
      toast('Superseded; showing the replacement.');
      onClose();
      navigate(`/node/${r.new_id}`);
    } catch (e) {
      setErr(toApiError(e).message);
    }
  };
  return (
    <Modal title="Supersede with a new node" onClose={onClose} wide>
      <form className="form" onSubmit={(e) => (e.preventDefault(), save())}>
        <p className="muted small" style={{ margin: 0 }}>
          The current node becomes <b>superseded</b> (kept in history, hidden from context and search) and a new active {node.kind} replaces it.
        </p>
        <label>New title<input className="input" value={title} onChange={(e) => setTitle((e.target as HTMLInputElement).value)} /></label>
        <label>New body<textarea className="input" rows={10} value={body} onChange={(e) => setBody((e.target as HTMLTextAreaElement).value)} /></label>
        <label>Attributes (JSON)<textarea className="input" rows={6} value={attrs} onChange={(e) => setAttrs((e.target as HTMLTextAreaElement).value)} /></label>
        {carry.length > 0 && (
          <label className="check">
            <input type="checkbox" checked={keepLinks} onChange={(e) => setKeepLinks((e.target as HTMLInputElement).checked)} />
            keep outgoing links ({carry.map((e) => `${e.type} → ${e.peer?.title ?? e.to_id}`).join(', ')})
          </label>
        )}
        <label>Reason<input className="input" value={reason} onChange={(e) => setReason((e.target as HTMLInputElement).value)} placeholder="why the old version is no longer valid" /></label>
        {err && <div className="error-box">{err}</div>}
        <div className="actions">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className="btn primary">Supersede</button>
        </div>
      </form>
    </Modal>
  );
}

function StatusModal({ node, onClose, onDone }: { node: Node; onClose: () => void; onDone: () => void }) {
  const archiving = node.status === 'active';
  const [reason, setReason] = useState('');
  const [err, setErr] = useState('');
  const save = async () => {
    if (!reason.trim()) {
      setErr('A reason is required.');
      return;
    }
    try {
      if (archiving) await api.post(`/nodes/${node.id}:archive`, { reason, expected_version: node.version });
      else await api.patch(`/nodes/${node.id}`, { patch: { status: 'active' }, reason, expected_version: node.version });
      toast(archiving ? 'Archived.' : 'Restored.');
      onDone();
    } catch (e) {
      setErr(toApiError(e).message);
    }
  };
  return (
    <Modal title={archiving ? 'Archive node' : 'Restore node'} onClose={onClose}>
      <form className="form" onSubmit={(e) => (e.preventDefault(), save())}>
        <p className="muted small" style={{ margin: 0 }}>
          {archiving
            ? 'Archived nodes leave context and search but stay in history. This is the UI form of deletion; hard delete is `lore purge` in the CLI.'
            : 'The node becomes active again.'}
        </p>
        <label>Reason<input className="input" autoFocus value={reason} onChange={(e) => setReason((e.target as HTMLInputElement).value)} /></label>
        {err && <div className="error-box">{err}</div>}
        <div className="actions">
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
          <button type="submit" className={`btn ${archiving ? 'danger' : 'primary'}`}>{archiving ? 'Archive' : 'Restore'}</button>
        </div>
      </form>
    </Modal>
  );
}

function Edges({ edges }: { edges: EdgeView[] }) {
  const groups = new Map<string, EdgeView[]>();
  for (const e of edges) {
    const k = `${e.direction === 'out' ? '→' : '←'} ${e.type}`;
    groups.set(k, [...(groups.get(k) ?? []), e]);
  }
  if (!edges.length) return <div className="muted small">No edges.</div>;
  return (
    <>
      {[...groups.entries()].map(([k, list]) => (
        <Fragment key={k}>
          <div className="small muted" style={{ marginTop: '6px' }}>{k} ({list.length})</div>
          <ul className="edge-list small">
            {list.slice(0, 25).map((e, i) => {
              const peerId = e.direction === 'out' ? e.to_id : e.from_id;
              return (
                <li key={i}>
                  {e.peer && <KindBadge kind={e.peer.kind} />}
                  <Link href={`/node/${peerId}`}>{e.peer?.title ?? peerId}</Link>
                  {e.peer && <StatusBadge status={e.peer.status} />}
                </li>
              );
            })}
            {list.length > 25 && <li className="muted">… and {list.length - 25} more</li>}
          </ul>
        </Fragment>
      ))}
    </>
  );
}

export function NodePage({ id }: { id: string; params: URLSearchParams }) {
  const res = useApi<NodeView>(`/nodes/${id}`, { with_edges: true });
  const hist = useApi<Page<HistoryItem>>(`/nodes/${id}/history`, { limit: 100 });
  const [ver, setVer] = useState<number | null>(null);
  const [modal, setModal] = useState<'edit' | 'supersede' | 'status' | null>(null);
  useEffect(() => setVer(null), [id]);

  if (res.error) return <div className="page"><ErrorBox error={res.error} onRetry={res.reload} /></div>;
  if (!res.data) return <div className="page"><Spinner /></div>;
  const { node, project, edges = [] } = res.data;
  const writable = !SERVICE_KINDS.includes(node.kind);
  // Commitments keep their status in attrs, so restoring old content would also reopen or close them.
  const restorable = writable && node.status === 'active' && !['component', 'commitment'].includes(node.kind);
  const reload = () => {
    setModal(null);
    res.reload();
    hist.reload();
  };
  async function restore(version: number) {
    if (!window.confirm(`Restore the content of v${version} as a new version? Status and links will stay unchanged.`)) return;
    try {
      const history = await api.get<Page<HistoryItem>>(`/nodes/${node.id}/history`, { limit: 100, with_snapshots: true });
      const old = history.items.find((item) => item.version === version)?.snapshot;
      if (!old) return toast('Version unavailable. Reload the page.');
      const attrs: Record<string, unknown> = { ...old.attrs };
      for (const key of Object.keys(node.attrs)) {
        if (!(key in old.attrs)) attrs[key] = null;
      }
      const patch = { title: old.title, body: old.body, summary: old.summary, tags: old.tags, attrs };
      await api.patch(`/nodes/${node.id}`, { patch, reason: `Restored content from v${version}`, expected_version: node.version });
      setVer(null);
      reload();
      toast('Restored as a new version.');
    } catch (e) {
      toast(toApiError(e).message);
    }
  }
  const component = edges.find((e) => e.type === 'belongs_to' && e.direction === 'out' && e.peer?.kind === 'component')?.peer;
  const supersededBy = edges.find((e) => e.type === 'supersedes' && e.direction === 'in')?.peer;
  return (
    <div className="page">
      <div className="node-head">
        <KindBadge kind={node.kind} />
        <StatusBadge status={node.status} />
        <span className="muted small">
          {project ?? 'global'}
          {component ? ` / ${component.title}` : ''} · v{node.version} · {node.created_by}
        </span>
        <span className="spacer" />
        <Link href={`/graph?focus=${node.id}`} className="btn small">Graph</Link>
        {writable && node.status !== 'draft' && node.status !== 'rejected' && (
          <>
            <button className="btn small" disabled={node.status === 'superseded'} onClick={() => setModal('edit')}>Update</button>
            <button className="btn small" disabled={node.status !== 'active'} onClick={() => setModal('supersede')}>Supersede</button>
            <button className={`btn small ${node.status === 'active' ? 'danger' : ''}`} disabled={node.status === 'superseded'} onClick={() => setModal('status')}>
              {node.status === 'archived' ? 'Restore' : 'Archive'}
            </button>
          </>
        )}
        {node.status === 'draft' && <Link href="/inbox" className="btn small primary">Review in inbox</Link>}
      </div>
      <h1 style={{ margin: '10px 0' }}>{node.title}</h1>
      {supersededBy && (
        <div className="warn-box">
          Superseded by <Link href={`/node/${supersededBy.id}`}>{supersededBy.title}</Link>
        </div>
      )}
      <div className="node-grid">
        <div>
          <div className="card pad">
            {node.summary && node.summary !== node.title && <p className="muted" style={{ marginTop: 0 }}>{node.summary}</p>}
            {node.body ? <Markdown text={node.body} /> : <span className="muted">No body.</span>}
          </div>
          {node.evidence && (
            <>
              <h3>Evidence</h3>
              <blockquote className="evidence">{node.evidence}</blockquote>
            </>
          )}
          {Object.keys(node.attrs ?? {}).length > 0 && (
            <>
              <h3>Attributes</h3>
              <div className="card pad">
                <dl className="kv">
                  {Object.entries(node.attrs).map(([k, v]) => (
                    <Fragment key={k}>
                      <dt>{k}</dt>
                      <dd>{prettyValue(v)}</dd>
                    </Fragment>
                  ))}
                </dl>
              </div>
            </>
          )}
          {ver !== null && (
            <div className="card pad" style={{ marginTop: '12px' }}>
              <DiffView id={node.id} version={ver} />
            </div>
          )}
        </div>
        <div className="grid">
          <div className="card pad">
            <dl className="kv small">
              <dt>id</dt><dd className="mono">{node.id}</dd>
              <dt>created</dt><dd>{fmtTime(node.created_at)}</dd>
              <dt>updated</dt><dd>{fmtTime(node.updated_at)}</dd>
              <dt>valid</dt><dd>{fmtTime(node.valid_from)} – {node.valid_to ? fmtTime(node.valid_to) : 'now'}</dd>
              {node.tags.length > 0 && (<><dt>tags</dt><dd>{node.tags.join(', ')}</dd></>)}
              {node.confidence !== undefined && (<><dt>confidence</dt><dd>{Math.round(node.confidence * 100)}%</dd></>)}
              <dt>embedding</dt><dd>{node.embedding_status}</dd>
            </dl>
          </div>
          <div className="card pad">
            <h2>Edges</h2>
            <Edges edges={edges} />
          </div>
          <div className="card pad">
            <h2>History</h2>
            <ErrorBox error={hist.error} />
            <ul className="edge-list small history">
              {hist.data?.items.map((h) => (
                <li key={h.version} className={ver === h.version ? 'sel' : ''} onClick={() => setVer(h.version === ver ? null : h.version)} title="Show the diff to the previous version">
                  <b>v{h.version}</b>
                  {restorable && h.version < node.version && (
                    <button className="btn" onClick={(event) => { event.stopPropagation(); void restore(h.version); }}>Restore</button>
                  )}
                  <span>{h.reason}</span>
                  <span className="muted">· {h.changed_by} · {fmtTime(h.created_at)}</span>
                  {h.changed_fields.length > 0 && <span className="muted">· {h.changed_fields.join(', ')}</span>}
                </li>
              ))}
            </ul>
          </div>
        </div>
      </div>
      {modal === 'edit' && <EditModal node={node} onClose={() => setModal(null)} onDone={reload} />}
      {modal === 'supersede' && <SupersedeModal node={node} edges={edges} onClose={() => setModal(null)} />}
      {modal === 'status' && <StatusModal node={node} onClose={() => setModal(null)} onDone={reload} />}
    </div>
  );
}
