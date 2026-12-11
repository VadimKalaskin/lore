import type { Core, ElementDefinition } from 'cytoscape';
import { useEffect, useRef, useState } from 'react';
import { KIND_COLORS, api, type Graph, type GraphNode, type Kind, type Meta, type Project } from '../api';
import { NodePanel } from '../components/NodePanel';
import { bindHover, fitCapped, useCytoscape, type FcoseLayoutOptions } from '../components/cy';
import { Chips, ErrorBox, ProjectSelect, Spinner, listParam, setParams, toApiError, useApi } from '../lib';

const DEFAULT_KINDS: Kind[] = ['project', 'component', 'decision', 'convention', 'plan', 'change', 'note', 'term', 'ticket'];
const STATUSES = ['active', 'superseded', 'archived'];
// Structural nodes get bigger labels; leaf-like kinds smaller ones.
const MAJOR_KINDS = new Set(['project', 'component']);
const MINOR_KINDS = new Set(['note', 'term', 'ticket', 'commit', 'source', 'commitment', 'change']);

const EDGE_COLORS: Record<string, string> = {
  belongs_to: '#9ca3af', supersedes: '#a855f7', relates_to: '#64748b', depends_on: '#3b82f6',
  implements: '#ec4899', affects: '#ef4444', derived_from: '#a8a29e', contradicts: '#f97316',
};

function elements(nodes: GraphNode[], edges: Graph['edges'], focus: string): ElementDefinition[] {
  const out: ElementDefinition[] = nodes.map((n) => ({
    group: 'nodes',
    data: {
      id: n.id, label: n.title, kind: n.kind,
      weight: MAJOR_KINDS.has(n.kind) ? 2 : MINOR_KINDS.has(n.kind) ? 0 : 1, status: n.status, hop: n.hop,
      color: KIND_COLORS[n.kind], size: 18 + Math.min(26, Math.log2(1 + n.degree) * 4),
      hidden: n.hidden_neighbors, focus: n.id === focus ? 1 : 0,
    },
  }));
  const ids = new Set(nodes.map((n) => n.id));
  for (const e of edges) {
    if (!ids.has(e.from_id) || !ids.has(e.to_id)) continue;
    out.push({
      group: 'edges',
      data: { id: e.id ?? `${e.type}:${e.from_id}:${e.to_id}`, source: e.from_id, target: e.to_id, type: e.type, color: EDGE_COLORS[e.type] ?? '#888' },
    });
  }
  return out;
}

/** Force layout tuned for ego networks; labels count as node size. */
function forceOptions(n: number, randomize: boolean): FcoseLayoutOptions {
  return {
    name: 'fcose',
    animate: false,
    randomize,
    quality: 'default',
    nodeDimensionsIncludeLabels: true,
    nodeRepulsion: () => 9000,
    idealEdgeLength: () => (n > 120 ? 70 : 90),
    edgeElasticity: () => 0.3,
    gravity: 0.3,
    nodeSeparation: 60,
    packComponents: true,
    numIter: 2500,
  };
}

function runLayout(cy: Core, focus: string) {
  cy.resize();
  const n = cy.nodes().length;
  const perRing = 90;
  cy.nodes().forEach((node, i) => void node.data('ring', Math.floor(i / perRing) % 9));
  const layout =
    n > 250
      ? cy.layout({
          name: 'concentric',
          // Rings by hop; big hops are split into several rings by index.
          concentric: (node) => 100 - Number(node.data('hop')) * 10 - (node.data('ring') ?? 0),
          levelWidth: () => 1, minNodeSpacing: 4, animate: false,
        })
      : cy.layout(forceOptions(n, true));
  layout.run();
  const f = cy.getElementById(focus);
  fitCapped(cy, 48, 1.5, f.nonempty() ? f : undefined);
}

export function GraphPage({ params }: { params: URLSearchParams }) {
  const focusParam = params.get('focus') ?? '';
  const projectParam = params.get('project') ?? '';
  const depth = Number(params.get('depth') ?? 1);
  const kinds = params.has('kinds') ? listParam(params, 'kinds') : DEFAULT_KINDS;
  const statuses = params.has('statuses') ? listParam(params, 'statuses') : ['active', 'superseded'];
  const edgeTypes = listParam(params, 'edge_types');
  const includeGlobal = params.get('include_global') === 'true';
  const meta = useApi<Meta>('/meta');

  // Never start from the whole graph: without focus/project pick the
  // project with the most curated knowledge.
  const projects = useApi<{ items: Project[] }>(!focusParam && !projectParam ? '/projects' : null);
  useEffect(() => {
    if (!projects.data?.items.length) return;
    const curated = ['decision', 'convention', 'plan', 'change', 'note', 'term'];
    const score = (p: Project) => curated.reduce((s, k) => s + (p.counts[k] ?? 0), 0);
    const best = [...projects.data.items].sort((a, b) => score(b) - score(a))[0];
    setParams({ project: best.slug });
  }, [projects.data]);

  const start = focusParam ? { focus: focusParam } : projectParam ? { project: projectParam } : null;
  const q = { ...start, depth, kinds, statuses, edge_types: edgeTypes, include_global: includeGlobal || undefined };
  const res = useApi<Graph>(start ? '/graph' : null, q);
  const [selected, setSelected] = useState<string | null>(null);
  const [stats, setStats] = useState({ nodes: 0, edges: 0 });
  const [expanding, setExpanding] = useState(false);
  const known = useRef(new Map<string, GraphNode>());
  // Cytoscape handlers are bound once; they call the latest expand.
  const expandRef = useRef<(id: string) => void>(() => {});

  const { ref, cyRef } = useCytoscape(
    (c) => [
      {
        selector: 'node',
        style: {
          'background-color': 'data(color)', label: 'data(label)', color: c.text, 'font-size': 10,
          'text-valign': 'bottom', 'text-margin-y': 3, width: 'data(size)', height: 'data(size)', 'border-width': 0,
          // One ellipsized line with a soft backdrop keeps dense clusters legible;
          // the full title shows on hover / selection.
          'text-wrap': 'ellipsis', 'text-max-width': '130px',
          'text-background-color': c.panel, 'text-background-opacity': 0.8, 'text-background-padding': '1px',
          'text-background-shape': 'roundrectangle',
          'min-zoomed-font-size': 5,
        },
      },
      { selector: 'node[weight = 2]', style: { 'font-size': 12, 'font-weight': 'bold', 'text-max-width': '180px' } },
      { selector: 'node[weight = 0]', style: { 'font-size': 9, 'text-max-width': '110px', color: c.muted } },
      {
        selector: 'node.hover, node:selected',
        style: {
          'text-wrap': 'wrap', 'text-max-width': '240px', 'font-size': 11, color: c.text, 'min-zoomed-font-size': 0,
          'text-background-opacity': 1, 'z-index': 100,
        },
      },
      { selector: 'node[status = "superseded"]', style: { opacity: 0.35 } },
      { selector: 'node[status = "archived"]', style: { opacity: 0.5, 'border-width': 2, 'border-style': 'dashed', 'border-color': c.muted } },
      { selector: 'node[hidden > 0]', style: { 'border-width': 2, 'border-color': c.muted, 'border-style': 'double' } },
      { selector: 'node[focus = 1]', style: { 'border-width': 3, 'border-color': c.accent, 'border-style': 'solid', 'font-weight': 'bold' } },
      { selector: 'node:selected', style: { 'border-width': 3, 'border-color': c.text, 'border-style': 'solid' } },
      {
        selector: 'edge',
        style: {
          width: 1.4, 'line-color': 'data(color)', 'target-arrow-color': 'data(color)', 'target-arrow-shape': 'triangle',
          'curve-style': 'bezier', 'arrow-scale': 0.8, opacity: 0.8,
        },
      },
      { selector: 'edge[type = "belongs_to"]', style: { width: 0.8, opacity: 0.45, 'target-arrow-shape': 'none' } },
      { selector: 'edge[type = "contradicts"]', style: { 'line-style': 'dashed', width: 2 } },
      { selector: 'edge:selected', style: { label: 'data(type)', 'font-size': 9, color: c.text, 'text-outline-color': c.panel, 'text-outline-width': 2 } },
    ],
    (cy) => {
      bindHover(cy);
      cy.on('tap', 'node', (e) => setSelected(e.target.id()));
      cy.on('tap', (e) => e.target === cy && setSelected(null));
      cy.on('dbltap', 'node', (e) => expandRef.current(e.target.id()));
    },
  );

  // A new start or new filters reset the canvas.
  useEffect(() => {
    const cy = cyRef.current;
    if (!cy || !res.data) return;
    known.current = new Map(res.data.nodes.map((n) => [n.id, n]));
    cy.elements().remove();
    cy.add(elements(res.data.nodes, res.data.edges, res.data.focus));
    runLayout(cy, res.data.focus);
    setStats({ nodes: cy.nodes().length, edges: cy.edges().length });
    setSelected(null);
  }, [res.data]);

  /** Merges the ego network of one node into the canvas. */
  const expand = async (id: string) => {
    const cy = cyRef.current;
    if (!cy) return;
    setExpanding(true);
    try {
      const g = await api.get<Graph>('/graph', { focus: id, depth: 1, kinds, statuses, edge_types: edgeTypes });
      const room = 500 - cy.nodes().length;
      const fresh = g.nodes.filter((n) => !known.current.has(n.id)).slice(0, Math.max(0, room));
      fresh.forEach((n) => known.current.set(n.id, { ...n, hop: (known.current.get(id)?.hop ?? 0) + 1 }));
      const all = [...known.current.values()];
      const els = elements(all, g.edges, res.data?.focus ?? '').filter((el) => cy.getElementById(String(el.data.id)).empty());
      const origin = cy.getElementById(id).position();
      cy.add(els.map((el) => (el.group === 'nodes' ? { ...el, position: { x: origin.x + (Math.random() - 0.5) * 160, y: origin.y + (Math.random() - 0.5) * 160 } } : el)));
      if (fresh.length) {
        cy.layout(forceOptions(cy.nodes().length, false)).run();
      }
      setStats({ nodes: cy.nodes().length, edges: cy.edges().length });
    } catch (e) {
      alert(toApiError(e).message);
    } finally {
      setExpanding(false);
    }
  };

  expandRef.current = expand;

  const kindOptions = (meta.data?.kinds ?? DEFAULT_KINDS) as string[];
  return (
    <div className="page full">
      <div className="page-head">
        <h1>Graph</h1>
        <span className="sub">
          {focusParam ? 'ego network of a node' : projectParam ? `ego network of ${projectParam}` : ''} · {stats.nodes} nodes, {stats.edges} edges
          {res.data?.truncated && <span className="pill-warn"> · truncated to 500 nodes</span>}
        </span>
        {(res.loading || expanding) && <Spinner label={expanding ? 'Expanding…' : 'Loading…'} />}
      </div>
      <div className="toolbar">
        <ProjectSelect value={focusParam ? '' : projectParam} onChange={(v) => setParams({ project: v, focus: '' })} allLabel={focusParam ? 'Focused node' : 'Pick a project'} />
        <select className="input" value={String(depth)} onChange={(e) => setParams({ depth: (e.target as HTMLSelectElement).value === '1' ? '' : (e.target as HTMLSelectElement).value })} aria-label="Depth">
          <option value="1">depth 1</option>
          <option value="2">depth 2</option>
        </select>
        <label className="check" title="With a project start: also global decisions and conventions reachable by edges">
          <input type="checkbox" checked={includeGlobal} onChange={(e) => setParams({ include_global: (e.target as HTMLInputElement).checked })} />
          include global
        </label>
        <Chips label="Status" options={STATUSES} value={statuses} onChange={(v) => setParams({ statuses: v })} />
      </div>
      <div className="toolbar">
        <Chips label="Kinds" options={kindOptions} value={kinds} colors={KIND_COLORS} onChange={(v) => setParams({ kinds: v })} />
      </div>
      <div className="toolbar">
        <Chips label="Edges" options={meta.data?.edge_types ?? Object.keys(EDGE_COLORS)} value={edgeTypes} colors={EDGE_COLORS} onChange={(v) => setParams({ edge_types: v })} />
        <span className="muted small">{edgeTypes.length ? '' : '(all)'} · click a node for details, double-click to expand</span>
      </div>
      <ErrorBox error={res.error ?? projects.error} onRetry={res.reload} />
      <div className={`graph-wrap ${selected ? '' : 'no-panel'}`}>
        <div ref={ref} className="cy" aria-label="Knowledge graph" />
        {selected && (
          <NodePanel
            id={selected}
            onClose={() => setSelected(null)}
            actions={
              <>
                <button className="btn small" onClick={() => expand(selected)} disabled={expanding}>Expand</button>
                <button className="btn small" onClick={() => setParams({ focus: selected, project: '' })}>Focus here</button>
              </>
            }
          />
        )}
      </div>
    </div>
  );
}
