import { useEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { KIND_COLORS, type Lane, type Timeline, type TimelineItem } from '../api';
import { Chips, Empty, ErrorBox, Spinner, listParam, navigate, setParams, useApi } from '../lib';

const DAY = 86400000;
const MAX_RANGE = 5 * 365 * DAY;
const MIN_RANGE = 6 * 3600000;
const LABEL_W = 190;
const LANE_H = 38;
const AXIS_H = 26;
const KINDS = ['decision', 'change', 'plan', 'commit'];
const PRESETS: [string, number][] = [['7d', 7], ['30d', 30], ['90d', 90], ['1y', 365], ['3y', 3 * 365]];

interface Range { from: number; to: number }

function parseRange(p: URLSearchParams): Range {
  const to = p.get('to') ? Date.parse(p.get('to')!) : Date.now();
  const from = p.get('from') ? Date.parse(p.get('from')!) : to - 90 * DAY;
  return { from, to };
}

function clampRange(r: Range): Range {
  let { from, to } = r;
  const now = Date.now() + DAY;
  if (to - from > MAX_RANGE) from = to - MAX_RANGE;
  if (to - from < MIN_RANGE) from = to - MIN_RANGE;
  if (to > now) {
    from -= to - now;
    to = now;
  }
  return { from: Math.round(from), to: Math.round(to) };
}

/** Axis ticks with a step that fits the range. */
function ticks(r: Range, width: number): { t: number; label: string }[] {
  const span = r.to - r.from;
  const maxTicks = Math.max(2, Math.floor(width / 90));
  const steps: [number, (d: Date) => string][] = [
    [3600000, (d) => d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })],
    [6 * 3600000, (d) => d.toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit' })],
    [DAY, (d) => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })],
    [7 * DAY, (d) => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })],
    [30 * DAY, (d) => d.toLocaleDateString(undefined, { month: 'short', year: '2-digit' })],
    [91 * DAY, (d) => d.toLocaleDateString(undefined, { month: 'short', year: 'numeric' })],
    [365 * DAY, (d) => String(d.getFullYear())],
  ];
  const [step, fmt] = steps.find(([s]) => span / s <= maxTicks) ?? steps[steps.length - 1];
  const out: { t: number; label: string }[] = [];
  const first = new Date(r.from);
  if (step >= 30 * DAY) {
    const d = new Date(first.getFullYear(), first.getMonth() + 1, 1);
    const months = Math.round(step / (30 * DAY));
    for (; d.getTime() < r.to; d.setMonth(d.getMonth() + months)) out.push({ t: d.getTime(), label: fmt(d) });
  } else {
    const offset = step >= DAY ? new Date(r.from).getTimezoneOffset() * 60000 : 0;
    let t = Math.ceil((r.from - offset) / step) * step + offset;
    for (; t < r.to; t += step) out.push({ t, label: fmt(new Date(t)) });
  }
  return out;
}

interface Tip { x: number; y: number; item: TimelineItem; lane: string }

function laneName(l: Lane) {
  return l.project ?? 'global';
}

export function TimelinePage({ params }: { params: URLSearchParams }) {
  const kinds = params.has('kinds') ? listParam(params, 'kinds') : KINDS;
  const merges = params.get('include_merges') === 'true';
  const inactive = params.get('include_inactive') === 'true';
  const urlRange = parseRange(params);
  const [view, setView] = useState<Range>(urlRange);
  const [width, setWidth] = useState(900);
  const [tip, setTip] = useState<Tip | null>(null);
  const wrap = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; range: Range } | null>(null);
  const commitTimer = useRef(0);

  useEffect(() => setView(urlRange), [params.get('from'), params.get('to')]);

  useEffect(() => {
    if (!wrap.current) return;
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(400, e.contentRect.width)));
    ro.observe(wrap.current);
    return () => ro.disconnect();
  }, []);

  // Without from/to in the URL the server picks the default range (last
  // 90 days); computing "now" here would change the request every render.
  const res = useApi<Timeline>('/timeline', {
    from: params.get('from') ?? undefined, to: params.get('to') ?? undefined,
    kinds: kinds.length === KINDS.length ? undefined : kinds,
    include_merges: merges || undefined, include_inactive: inactive || undefined,
  });

  useEffect(() => {
    if (res.data && !params.get('from') && !params.get('to')) setView({ from: Date.parse(res.data.from), to: Date.parse(res.data.to) });
  }, [res.data]);

  /** Shows a range at once and fetches it after the user pauses. */
  const changeRange = (r: Range, delay = 300) => {
    const c = clampRange(r);
    setView(c);
    clearTimeout(commitTimer.current);
    commitTimer.current = window.setTimeout(
      () => setParams({ from: new Date(c.from).toISOString(), to: new Date(c.to).toISOString() }),
      delay,
    );
  };

  const chartW = width - LABEL_W - 12;
  const x = (t: number) => LABEL_W + ((t - view.from) / (view.to - view.from)) * chartW;
  const lanes = res.data?.lanes ?? [];
  const height = AXIS_H + lanes.length * LANE_H + 8;
  const tickList = useMemo(() => ticks(view, chartW), [view.from, view.to, chartW]);

  const zoom = (factor: number, center?: number) => {
    const c = center ?? (view.from + view.to) / 2;
    changeRange({ from: c - (c - view.from) * factor, to: c + (view.to - c) * factor });
  };

  const onWheel = (e: WheelEvent) => {
    e.preventDefault();
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const px = e.clientX - rect.left - LABEL_W;
    const center = view.from + (px / chartW) * (view.to - view.from);
    if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) {
      const shift = (e.deltaX / chartW) * (view.to - view.from);
      changeRange({ from: view.from + shift, to: view.to + shift });
    } else zoom(e.deltaY > 0 ? 1.2 : 1 / 1.2, Math.min(view.to, Math.max(view.from, center)));
  };
  // React registers wheel listeners as passive, so preventDefault would not
  // stop the page from scrolling: attach a native non-passive listener.
  const wheelRef = useRef(onWheel);
  wheelRef.current = onWheel;
  useEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const on = (e: WheelEvent) => wheelRef.current(e);
    el.addEventListener('wheel', on, { passive: false });
    return () => el.removeEventListener('wheel', on);
  }, []);

  const onDown = (e: MouseEvent) => {
    if ((e.target as Element).closest('.item')) return;
    drag.current = { x: e.clientX, range: view };
  };
  const onMove = (e: MouseEvent) => {
    if (!drag.current) return;
    const dt = ((drag.current.x - e.clientX) / chartW) * (drag.current.range.to - drag.current.range.from);
    setView({ from: drag.current.range.from + dt, to: drag.current.range.to + dt });
  };
  const onUp = () => {
    if (!drag.current) return;
    drag.current = null;
    changeRange(view, 0);
  };

  const show = (e: MouseEvent, item: TimelineItem, lane: string) => setTip({ x: e.clientX + 12, y: e.clientY + 12, item, lane });

  const renderItem = (it: TimelineItem, lane: string, y: number, planIndex = 0) => {
    const t = Date.parse(it.at);
    const cx = x(t);
    const common = {
      className: 'item',
      onMouseMove: (e: MouseEvent) => show(e, it, lane),
      onMouseLeave: () => setTip(null),
      onClick: () => navigate(`/node/${it.id}`),
      opacity: it.status === 'active' ? 1 : 0.4,
    };
    switch (it.kind) {
      case 'plan': {
        // Finished plans without a due date end where they start; open
        // ones run to the end of the view.
        const closed = it.plan_status === 'done' || it.plan_status === 'dropped';
        const end = it.end ? Date.parse(it.end) : closed ? t : view.to;
        const x1 = Math.max(LABEL_W, cx);
        const x2 = Math.min(LABEL_W + chartW, x(end));
        if (x2 < LABEL_W || x1 > LABEL_W + chartW) return null;
        // Overlapping plans of one lane are staggered in three rows.
        return <rect key={it.id} {...common} x={x1} y={y + 3 + (planIndex % 3) * 6} width={Math.max(4, x2 - x1)} height={5} rx={2} fill={KIND_COLORS.plan} />;
      }
      case 'decision':
        if (cx < LABEL_W || cx > LABEL_W + chartW) return null;
        return <rect key={it.id} {...common} x={cx - 5} y={y + 13} width={10} height={10} fill={KIND_COLORS.decision} transform={`rotate(45 ${cx} ${y + 18})`} />;
      case 'change':
        if (cx < LABEL_W || cx > LABEL_W + chartW) return null;
        return <circle key={it.id} {...common} cx={cx} cy={y + 18} r={it.breaking ? 6.5 : 5} fill={it.breaking ? '#dc2626' : '#fb923c'} stroke={it.breaking ? '#7f1d1d' : 'none'} />;
      default:
        if (cx < LABEL_W || cx > LABEL_W + chartW) return null;
        return <rect key={it.id} {...common} x={cx - 1} y={y + 22} width={2.5} height={12} fill={KIND_COLORS.commit} opacity={it.merge ? 0.4 : 0.9} />;
    }
  };

  const span = view.to - view.from;
  return (
    <div className="page full">
      <div className="page-head">
        <h1>Timeline</h1>
        <span className="sub">
          {new Date(view.from).toLocaleDateString()} – {new Date(view.to).toLocaleDateString()} · drag to pan, wheel to zoom, click an item to open it
        </span>
        {res.loading && <Spinner />}
      </div>
      <div className="toolbar">
        {PRESETS.map(([label, days]) => (
          <button key={label} className={`btn small ${Math.abs(span - days * DAY) < DAY ? 'primary' : ''}`} onClick={() => changeRange({ from: Date.now() - days * DAY, to: Date.now() }, 0)}>
            {label}
          </button>
        ))}
        <button className="btn small" onClick={() => zoom(1 / 1.5)} title="Zoom in">＋</button>
        <button className="btn small" onClick={() => zoom(1.5)} title="Zoom out">－</button>
        <button className="btn small" onClick={() => changeRange({ from: view.from - span / 2, to: view.to - span / 2 }, 0)} title="Earlier">◀</button>
        <button className="btn small" onClick={() => changeRange({ from: view.from + span / 2, to: view.to + span / 2 }, 0)} title="Later">▶</button>
        <Chips label="Kinds" options={KINDS} value={kinds} colors={KIND_COLORS} onChange={(v) => setParams({ kinds: v.length === KINDS.length ? [] : v })} />
        <label className="check">
          <input type="checkbox" checked={merges} onChange={(e) => setParams({ include_merges: (e.target as HTMLInputElement).checked })} /> merge commits
        </label>
        <label className="check">
          <input type="checkbox" checked={inactive} onChange={(e) => setParams({ include_inactive: (e.target as HTMLInputElement).checked })} /> superseded / archived
        </label>
      </div>
      <div className="legend" style={{ marginBottom: '8px' }}>
        <span><i style={{ '--c': KIND_COLORS.decision, borderRadius: 0, transform: 'rotate(45deg)' } as never} /> decision</span>
        <span><i style={{ '--c': '#fb923c' } as never} /> change</span>
        <span><i style={{ '--c': '#dc2626' } as never} /> breaking change</span>
        <span><i style={{ '--c': KIND_COLORS.plan, borderRadius: '2px', width: '18px' } as never} /> plan (to due date)</span>
        <span><i style={{ '--c': KIND_COLORS.commit, borderRadius: 0, width: '3px' } as never} /> commit</span>
        <span><i style={{ '--c': KIND_COLORS.commit, opacity: 0.4, borderRadius: 0 } as never} /> commits per {res.data?.bucket ?? 'bucket'}</span>
        {res.data?.truncated && <span className="pill-warn">truncated: zoom in to see every item</span>}
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      <div
        ref={wrap}
        className="timeline-wrap"
        onMouseDown={onDown}
        onMouseMove={onMove}
        onMouseUp={onUp}
        onMouseLeave={onUp}
        style={{ cursor: drag.current ? 'grabbing' : 'grab' }}
      >
        {res.data && !lanes.length ? (
          <Empty>Nothing happened in this range.</Empty>
        ) : (
          <svg width={width} height={height} role="img" aria-label="Timeline">
            {tickList.map((tk) => (
              <g key={tk.t}>
                <line className="gridline" x1={x(tk.t)} x2={x(tk.t)} y1={AXIS_H - 4} y2={height} />
                <text className="axis" x={x(tk.t) + 3} y={16}>{tk.label}</text>
              </g>
            ))}
            {Date.now() > view.from && Date.now() < view.to && (
              <g>
                <line x1={x(Date.now())} x2={x(Date.now())} y1={AXIS_H - 6} y2={height} stroke="var(--accent)" strokeDasharray="3 3" />
                <text className="axis" x={x(Date.now()) + 3} y={height - 4} fill="var(--accent)">now</text>
              </g>
            )}
            {lanes.map((l, i) => {
              const y = AXIS_H + i * LANE_H;
              const max = Math.max(1, ...(l.commit_buckets ?? []).map((b) => b.count));
              return (
                <g key={l.project_id ?? 'global'}>
                  {i % 2 === 0 && <rect className="lane-bg" x={0} y={y} width={width} height={LANE_H} opacity={0.6} />}
                  <text className="lane-label" x={8} y={y + 22}>
                    {laneName(l).length > 24 ? laneName(l).slice(0, 23) + '…' : laneName(l)}
                  </text>
                  {(l.commit_buckets ?? []).map((b) => {
                    const x1 = Math.max(LABEL_W, x(Date.parse(b.start)));
                    const x2 = Math.min(LABEL_W + chartW, x(Date.parse(b.end)));
                    if (x2 <= x1) return null;
                    const h = 4 + (b.count / max) * (LANE_H - 10);
                    return (
                      <rect key={b.start} x={x1} y={y + LANE_H - 2 - h} width={Math.max(1, x2 - x1 - 1)} height={h} fill={KIND_COLORS.commit} opacity={0.4}>
                        <title>{`${b.count} commits · ${new Date(b.start).toLocaleDateString()}`}</title>
                      </rect>
                    );
                  })}
                  {(() => {
                    let plans = 0;
                    return l.items.map((it) => renderItem(it, laneName(l), y, it.kind === 'plan' ? plans++ : 0));
                  })()}
                </g>
              );
            })}
          </svg>
        )}
      </div>
      {tip && (
        <div className="tl-tip" style={{ left: `${tip.x}px`, top: `${tip.y}px` }}>
          <strong>{tip.item.title}</strong>
          <div className="muted">
            {tip.item.kind} · {tip.lane}
            {tip.item.component ? ` / ${tip.item.component}` : ''} · {new Date(tip.item.at).toLocaleString()}
          </div>
          {tip.item.kind === 'change' && (
            <div>
              {tip.item.change_type}
              {tip.item.breaking ? ' · BREAKING' : ''}
              {tip.item.affects?.length ? ` · affects ${tip.item.affects.join(', ')}` : ''}
            </div>
          )}
          {tip.item.kind === 'plan' && (
            <div>
              {tip.item.plan_status} · {tip.item.steps_done}/{tip.item.steps_total} steps
              {tip.item.end ? ` · due ${new Date(tip.item.end).toLocaleDateString()}` : ''}
            </div>
          )}
          {tip.item.kind === 'commit' && (
            <div className="mono">
              {tip.item.hash} {tip.item.ticket_keys?.join(' ')}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
