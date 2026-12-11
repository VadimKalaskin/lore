import type { ReactNode } from 'react';
import type { NodeView } from '../api';
import { ErrorBox, KindBadge, Link, Markdown, Spinner, StatusBadge, fmtTime, useApi } from '../lib';

/** Side panel with a node's essentials (Graph, Projects map). */
export function NodePanel(props: { id: string; actions?: ReactNode; onClose?: () => void }) {
  const res = useApi<NodeView>(`/nodes/${props.id}`, { with_edges: true });
  const v = res.data;
  return (
    <div className="card side-panel">
      <div className="row">
        <span className="muted small">Node</span>
        <span className="spacer" />
        {props.onClose && (
          <button className="btn ghost small" onClick={props.onClose} aria-label="Close panel">✕</button>
        )}
      </div>
      <ErrorBox error={res.error} />
      {res.loading && !v && <Spinner />}
      {v && (
        <>
          <div className="row" style={{ marginTop: '4px' }}>
            <KindBadge kind={v.node.kind} />
            <StatusBadge status={v.node.status} />
            <span className="small muted">{v.project ?? 'global'} · v{v.node.version}</span>
          </div>
          <h2 style={{ margin: '8px 0' }}>
            <Link href={`/node/${v.node.id}`}>{v.node.title}</Link>
          </h2>
          {v.node.summary && v.node.summary !== v.node.title && <p className="muted">{v.node.summary}</p>}
          <div className="row" style={{ margin: '8px 0' }}>
            <Link href={`/node/${v.node.id}`} className="btn small">Open page</Link>
            {props.actions}
          </div>
          {v.node.body && (
            <div style={{ maxHeight: '320px', overflow: 'auto', borderTop: '1px solid var(--border)', paddingTop: '8px' }}>
              <Markdown text={v.node.body.length > 4000 ? v.node.body.slice(0, 4000) + '\n\n…' : v.node.body} />
            </div>
          )}
          <h3>Edges ({v.edges?.length ?? 0})</h3>
          <ul className="edge-list small">
            {(v.edges ?? []).slice(0, 40).map((e, i) => (
              <li key={i}>
                <span className="badge muted">
                  {e.direction === 'out' ? '→' : '←'} {e.type}
                </span>
                {e.peer ? (
                  <>
                    <KindBadge kind={e.peer.kind} />
                    <Link href={`/node/${e.peer.id}`}>{e.peer.title}</Link>
                  </>
                ) : (
                  <span className="mono">{e.direction === 'out' ? e.to_id : e.from_id}</span>
                )}
              </li>
            ))}
            {(v.edges?.length ?? 0) > 40 && <li className="muted">… {v.edges!.length - 40} more on the node page</li>}
          </ul>
          <div className="small muted" style={{ marginTop: '8px' }}>Updated {fmtTime(v.node.updated_at)} by {v.node.created_by}</div>
        </>
      )}
    </div>
  );
}
