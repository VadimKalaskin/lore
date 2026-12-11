import type { ElementDefinition } from 'cytoscape';
import { useEffect, useState } from 'react';
import { KIND_COLORS, type MapEdge, type NodeView, type ProjectMap } from '../api';
import { NodePanel } from '../components/NodePanel';
import { bindHover, fitCapped, useCytoscape, type FcoseLayoutOptions } from '../components/cy';
import { ErrorBox, KindBadge, Link, Spinner, fmtDate, setParams, useApi } from '../lib';

function edgeLabel(e: MapEdge): string {
  const parts: string[] = [];
  if (e.affects) {
    if (e.affects.decisions) parts.push(`${e.affects.decisions} dec`);
    if (e.affects.changes) parts.push(`${e.affects.changes} chg${e.affects.breaking_changes ? ` (${e.affects.breaking_changes}!)` : ''}`);
  }
  if (e.depends_on) parts.push('depends on');
  return parts.join(' · ');
}

function EdgePanel({ edge, names, onClose }: { edge: MapEdge; names: Map<string, string>; onClose: () => void }) {
  const ids = edge.affects?.node_ids ?? [];
  return (
    <div className="card side-panel">
      <div className="row">
        <strong>{names.get(edge.from_id)}</strong> → <strong>{names.get(edge.to_id)}</strong>
        <span className="spacer" />
        <button className="btn ghost small" onClick={onClose} aria-label="Close panel">✕</button>
      </div>
      {edge.depends_on && <p>{names.get(edge.from_id)} depends on {names.get(edge.to_id)}.</p>}
      {edge.affects && (
        <>
          <p className="small">
            {edge.affects.decisions} decisions, {edge.affects.changes} changes ({edge.affects.breaking_changes} breaking) of{' '}
            {names.get(edge.from_id)} affect {names.get(edge.to_id)}; latest {fmtDate(edge.affects.last_at)}.
          </p>
          <h3>Contributing nodes</h3>
          <ul className="edge-list">
            {ids.map((id) => (
              <NodeLine key={id} id={id} />
            ))}
          </ul>
        </>
      )}
    </div>
  );
}

function NodeLine({ id }: { id: string }) {
  const r = useApi<NodeView>(`/nodes/${id}`, { with_edges: false });
  if (!r.data) return <li className="muted mono small">{id}</li>;
  return (
    <li>
      <KindBadge kind={r.data.node.kind} />
      <Link href={`/node/${id}`}>{r.data.node.title}</Link>
    </li>
  );
}

export function ProjectsMapPage({ params }: { params: URLSearchParams }) {
  const level = params.get('level') ?? 'project';
  const inactive = params.get('include_inactive') === 'true';
  const connectedOnly = params.get('all') !== 'true';
  const res = useApi<ProjectMap>('/projects/map', { level: level === 'project' ? undefined : level, include_inactive: inactive || undefined });
  const [selNode, setSelNode] = useState<string | null>(null);
  const [selEdge, setSelEdge] = useState<MapEdge | null>(null);

  const { ref, cyRef } = useCytoscape(
    (c) => [
      {
        selector: 'node',
        style: {
          'background-color': 'data(color)', label: 'data(label)', color: c.text, 'font-size': 11, 'text-valign': 'bottom',
          'text-margin-y': 4, width: 'data(size)', height: 'data(size)', 'text-outline-color': c.panel, 'text-outline-width': 2,
          'text-wrap': 'wrap', 'text-max-width': '160px', 'min-zoomed-font-size': 6,
          'text-background-color': c.panel, 'text-background-opacity': 0.8, 'text-background-padding': '1px',
          'text-background-shape': 'roundrectangle',
        },
      },
      { selector: 'node[global > 0]', style: { 'border-width': 3, 'border-color': '#f59e0b' } },
      { selector: 'node:selected', style: { 'border-width': 3, 'border-color': c.text } },
      { selector: 'node.hover', style: { 'min-zoomed-font-size': 0, 'z-index': 100 } },
      {
        selector: 'edge',
        style: {
          width: 'data(width)', 'line-color': 'data(color)', 'target-arrow-color': 'data(color)', 'target-arrow-shape': 'triangle',
          'curve-style': 'bezier', 'control-point-step-size': 70, label: 'data(label)', 'font-size': 10, color: c.text, 'text-outline-color': c.panel,
          'text-outline-width': 0, 'text-rotation': 'autorotate', 'text-background-color': c.panel,
          'text-background-opacity': 0.9, 'text-background-padding': '2px', 'text-background-shape': 'roundrectangle',
          'min-zoomed-font-size': 7,
        },
      },
      { selector: 'edge[dep = 1][aff = 0]', style: { 'line-style': 'dashed' } },
      { selector: 'edge:selected', style: { 'line-color': c.accent, 'target-arrow-color': c.accent } },
    ],
    (cy) => {
      bindHover(cy);
      cy.on('tap', 'node', (e) => (setSelEdge(null), setSelNode(e.target.id())));
      cy.on('tap', 'edge', (e) => (setSelNode(null), setSelEdge(e.target.data('edge'))));
      cy.on('tap', (e) => e.target === cy && (setSelNode(null), setSelEdge(null)));
    },
  );

  useEffect(() => {
    const cy = cyRef.current;
    const m = res.data;
    if (!cy || !m) return;
    const linked = new Set(m.edges.flatMap((e) => [e.from_id, e.to_id]));
    const nodes = m.nodes.filter(
      (n) => !connectedOnly || linked.has(n.id) || n.affected_by_global.decision + n.affected_by_global.change > 0,
    );
    const els: ElementDefinition[] = nodes.map((n) => {
      const total = n.counts.decision + n.counts.change;
      return {
        group: 'nodes',
        data: {
          id: n.id, color: KIND_COLORS[n.kind], size: 36 + Math.min(36, total * 3),
          label: `${n.slug}\n${n.counts.decision} dec · ${n.counts.change} chg`,
          global: n.affected_by_global.decision + n.affected_by_global.change,
        },
      };
    });
    const shown = new Set(nodes.map((n) => n.id));
    for (const e of m.edges) {
      if (!shown.has(e.from_id) || !shown.has(e.to_id)) continue;
      const weight = (e.affects?.decisions ?? 0) + (e.affects?.changes ?? 0);
      els.push({
        group: 'edges',
        data: {
          id: `${e.from_id}>${e.to_id}`, source: e.from_id, target: e.to_id, label: edgeLabel(e), edge: e,
          color: e.affects?.breaking_changes ? '#ef4444' : e.affects ? '#f59e0b' : '#3b82f6',
          width: 1.5 + Math.min(6, weight), dep: e.depends_on ? 1 : 0, aff: e.affects ? 1 : 0,
        },
      });
    }
    cy.elements().remove();
    cy.add(els);
    cy.resize();
    const n = nodes.length;
    if (n < 2) {
      cy.layout({ name: 'grid', animate: false }).run();
    } else if (n < 10) {
      // A few projects: an even ring, sized for its labels rather than the
      // canvas, so 3 nodes neither huddle in a corner nor get blown up.
      const r = Math.max(230, n * 60);
      const w = cy.width();
      const h = cy.height();
      cy.layout({
        name: 'circle', animate: false, avoidOverlap: true, nodeDimensionsIncludeLabels: true,
        startAngle: -Math.PI / 2, sort: (a, b) => b.data('size') - a.data('size'),
        boundingBox: { x1: w / 2 - r, y1: h / 2 - r, w: 2 * r, h: 2 * r },
      }).run();
    } else {
      const opts: FcoseLayoutOptions = {
        name: 'fcose', animate: false, randomize: true, nodeDimensionsIncludeLabels: true,
        nodeRepulsion: () => 20000, idealEdgeLength: () => 180, nodeSeparation: 100, packComponents: true,
      };
      cy.layout(opts).run();
    }
    fitCapped(cy, 80, 1.4);
  }, [res.data, connectedOnly]);

  const names = new Map((res.data?.nodes ?? []).map((n) => [n.id, n.slug]));
  const hiddenCount = res.data
    ? res.data.nodes.length - new Set(res.data.edges.flatMap((e) => [e.from_id, e.to_id])).size
    : 0;
  return (
    <div className="page full">
      <div className="page-head">
        <h1>Projects map</h1>
        <span className="sub">
          depends_on and affects between projects; edge labels count decisions and changes (! = breaking)
        </span>
        {res.loading && <Spinner />}
      </div>
      <div className="toolbar">
        <select className="input" value={level} onChange={(e) => setParams({ level: (e.target as HTMLSelectElement).value === 'project' ? '' : 'component' })} aria-label="Level">
          <option value="project">Projects</option>
          <option value="component">Projects and components</option>
        </select>
        <label className="check">
          <input type="checkbox" checked={inactive} onChange={(e) => setParams({ include_inactive: (e.target as HTMLInputElement).checked })} />
          count superseded / archived
        </label>
        <label className="check">
          <input type="checkbox" checked={!connectedOnly} onChange={(e) => setParams({ all: (e.target as HTMLInputElement).checked })} />
          show unconnected ({Math.max(0, hiddenCount)})
        </label>
        <span className="legend">
          <span><i style={{ '--c': '#f59e0b' } as never} /> affects</span>
          <span><i style={{ '--c': '#ef4444' } as never} /> with breaking changes</span>
          <span><i style={{ '--c': '#3b82f6' } as never} /> depends on (dashed)</span>
          <span><i style={{ '--c': 'transparent', border: '2px solid #f59e0b' } as never} /> affected by global</span>
        </span>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {res.data && !res.data.edges.length && (
        <div className="warn-box">No inter-project edges yet: link decisions and changes with <code>affects</code> or projects with <code>depends_on</code>.</div>
      )}
      <div className={`graph-wrap ${selNode || selEdge ? '' : 'no-panel'}`}>
        <div ref={ref} className="cy" aria-label="Projects map" />
        {selNode && (
          <NodePanel
            id={selNode}
            onClose={() => setSelNode(null)}
            actions={<Link href={`/graph?focus=${selNode}`} className="btn small">Graph</Link>}
          />
        )}
        {selEdge && <EdgePanel edge={selEdge} names={names} onClose={() => setSelEdge(null)} />}
      </div>
    </div>
  );
}
