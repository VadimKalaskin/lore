import { Fragment } from 'react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { KIND_COLORS, api, type BulkOutcome, type Inbox, type InboxItem, type ReviewOutcome } from '../api';
import {
  Chips, Empty, ErrorBox, KindBadge, Link, Markdown, Modal, ProjectSelect, Spinner, StatusBadge, ago, isTyping,
  listParam, navigate, prettyValue, setParams, toApiError, toast, useApi,
} from '../lib';

const PAGE = 50;

function Confidence({ v }: { v: number | null }) {
  if (v === null || v === undefined) return <span className="conf muted">conf —</span>;
  return <span className={`conf ${v < 0.7 ? 'low' : ''}`}>conf {Math.round(v * 100)}%</span>;
}

function AttrsTable({ attrs }: { attrs: Record<string, unknown> }) {
  const keys = Object.keys(attrs ?? {});
  if (!keys.length) return null;
  return (
    <dl className="kv">
      {keys.map((k) => (
        <Fragment key={k}>
          <dt>{k}</dt>
          <dd>{prettyValue(attrs[k])}</dd>
        </Fragment>
      ))}
    </dl>
  );
}

function EditModal(props: { item: InboxItem; onClose: () => void; onSave: (patch: Record<string, unknown>) => void }) {
  const d = props.item.draft;
  const [title, setTitle] = useState(d.title);
  const [summary, setSummary] = useState(d.summary ?? '');
  const [body, setBody] = useState(d.body);
  const [tags, setTags] = useState(d.tags.join(', '));
  const [attrs, setAttrs] = useState(JSON.stringify(d.attrs ?? {}, null, 2));
  const [err, setErr] = useState('');
  const submit = () => {
    const patch: Record<string, unknown> = {};
    if (title !== d.title) patch.title = title;
    if (summary !== (d.summary ?? '') && d.kind !== 'convention') patch.summary = summary;
    if (body !== d.body) patch.body = body;
    const tagList = tags.split(',').map((t) => t.trim()).filter(Boolean);
    if (tagList.join(',') !== d.tags.join(',')) patch.tags = tagList;
    try {
      const parsed = JSON.parse(attrs || '{}');
      if (JSON.stringify(parsed) !== JSON.stringify(d.attrs ?? {})) patch.attrs = parsed;
    } catch (e) {
      setErr(`attrs: ${(e as Error).message}`);
      return;
    }
    props.onSave(patch);
  };
  return (
    <Modal title="Edit and approve" onClose={props.onClose} wide>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
            e.preventDefault();
            submit();
          }
        }}
      >
        <label>
          Title
          <input className="input" value={title} onChange={(e) => setTitle((e.target as HTMLInputElement).value)} autoFocus />
        </label>
        {d.kind !== 'convention' && (
          <label>
            Summary (one line, ≤ 120 characters; empty = first sentence of body)
            <input className="input" maxLength={120} value={summary} onChange={(e) => setSummary((e.target as HTMLInputElement).value)} />
          </label>
        )}
        <label>
          Body (markdown)
          <textarea className="input" rows={8} value={body} onChange={(e) => setBody((e.target as HTMLTextAreaElement).value)} />
        </label>
        <label>
          Tags (comma-separated)
          <input className="input" value={tags} onChange={(e) => setTags((e.target as HTMLInputElement).value)} />
        </label>
        <label>
          Attributes (JSON, merged by key; null removes a key)
          <textarea className="input" rows={6} value={attrs} onChange={(e) => setAttrs((e.target as HTMLTextAreaElement).value)} />
        </label>
        {err && <div className="error-box">{err}</div>}
        <div className="actions">
          <span className="muted small"><kbd>⌘/Ctrl</kbd>+<kbd>Enter</kbd> to approve, <kbd>Esc</kbd> to cancel</span>
          <button type="button" className="btn" onClick={props.onClose}>Cancel</button>
          <button type="submit" className="btn primary">Approve edited</button>
        </div>
      </form>
    </Modal>
  );
}

function MergeModal(props: { item: InboxItem; onClose: () => void; onMerge: (into: string, reason: string) => void }) {
  const targets = [
    ...(props.item.update_of ? [{ id: props.item.update_of.id, title: props.item.update_of.title, note: 'update target' }] : []),
    ...props.item.duplicates.map((d) => ({ id: d.id, title: d.title, note: `${Math.round(d.similarity * 100)}% similar` })),
  ];
  const [into, setInto] = useState(targets[0]?.id ?? '');
  const [reason, setReason] = useState('');
  return (
    <Modal title="Merge into an existing node" onClose={props.onClose}>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          if (into.trim()) props.onMerge(into.trim(), reason);
        }}
      >
        <p className="muted small" style={{ margin: 0 }}>
          The draft body is appended to the target, the target gets the draft's evidence, and the draft is closed.
          The target must be an active {props.item.draft.kind}.
        </p>
        {targets.map((t) => (
          <label key={t.id} className="check" style={{ color: 'var(--text)', fontSize: '14px' }}>
            <input type="radio" name="into" checked={into === t.id} onChange={() => setInto(t.id)} />
            {t.title} <span className="muted small">({t.note})</span>
          </label>
        ))}
        <label>
          Target id
          <input className="input mono" value={into} onChange={(e) => setInto((e.target as HTMLInputElement).value)} autoFocus={!targets.length} placeholder="uuid of an active node" />
        </label>
        <label>
          Reason (optional)
          <input className="input" value={reason} onChange={(e) => setReason((e.target as HTMLInputElement).value)} placeholder="same rule, better wording" />
        </label>
        <div className="actions">
          <button type="button" className="btn" onClick={props.onClose}>Cancel</button>
          <button type="submit" className="btn primary" disabled={!into.trim()}>Merge</button>
        </div>
      </form>
    </Modal>
  );
}

function HelpModal({ onClose }: { onClose: () => void }) {
  const rows: [string, string][] = [
    ['j / ↓', 'next draft'], ['k / ↑', 'previous draft'], ['a', 'approve'], ['e', 'edit, then approve'],
    ['r', 'reject'], ['m', 'merge into an existing node'], ['x', 'select for bulk actions'],
    ['Shift+A', 'approve selected'], ['Shift+R', 'reject selected'], ['*', 'select all / none'], ['o', 'open the draft page'], ['?', 'this help'],
  ];
  return (
    <Modal title="Inbox shortcuts" onClose={onClose}>
      <table className="data">
        <tbody>
          {rows.map(([k, v]) => (
            <tr key={k}>
              <td><kbd>{k}</kbd></td>
              <td>{v}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Modal>
  );
}

function Detail({ item }: { item: InboxItem }) {
  const d = item.draft;
  return (
    <div>
      <div className="row small muted">
        <KindBadge kind={d.kind} />
        <span>{d.project ?? 'global'}</span>
        <Confidence v={d.confidence} />
        <span>by {d.created_by}</span>
        <span title={d.created_at}>{ago(d.created_at)}</span>
        <Link href={`/node/${d.id}`}>open</Link>
      </div>
      <h2 style={{ marginTop: '8px' }}>{d.title}</h2>
      <h3>Evidence</h3>
      <blockquote className="evidence">{d.evidence || '—'}</blockquote>
      <div className="small muted" style={{ marginTop: '6px' }}>
        {item.source ? (
          <>
            Source: <Link href={`/node/${item.source.id}`}>{item.source.title}</Link>{' '}
            <span className="mono">{item.source.uri}</span> <span className="badge muted">{item.source.source_type}</span>
          </>
        ) : (
          <>Source: proposed directly (lore_propose)</>
        )}
      </div>
      {item.update_of ? (
        <>
          <h3>Proposed update of an active node</h3>
          <div className="split">
            <div className="card pad">
              <div className="small muted">Current · v{item.update_of.version}</div>
              <strong>
                <Link href={`/node/${item.update_of.id}`}>{item.update_of.title}</Link>
              </strong>
              <Markdown text={item.update_of.body} />
            </div>
            <div className="card pad">
              <div className="small muted">Proposed</div>
              <strong>{d.title}</strong>
              <Markdown text={d.body} />
            </div>
          </div>
        </>
      ) : (
        <>
          <h3>Body</h3>
          <Markdown text={d.body || '_(empty)_'} />
        </>
      )}
      {Object.keys(d.attrs ?? {}).length > 0 && (
        <>
          <h3>Attributes</h3>
          <AttrsTable attrs={d.attrs} />
        </>
      )}
      <h3>Possible duplicates</h3>
      {item.duplicates.length ? (
        <ul className="edge-list">
          {item.duplicates.map((x) => (
            <li key={x.id}>
              <span className="badge muted">{Math.round(x.similarity * 100)}%</span>
              <KindBadge kind={x.kind} />
              <Link href={`/node/${x.id}`}>{x.title}</Link>
              <StatusBadge status={x.status} />
            </li>
          ))}
        </ul>
      ) : (
        <div className="muted small">None above the dedup threshold.</div>
      )}
      {item.links.length > 0 && (
        <>
          <h3>Proposed links</h3>
          <ul className="edge-list">
            {item.links.map((l) => (
              <li key={l.type + l.to_id}>
                <span className="badge muted">{l.type}</span>
                {l.peer ? <Link href={`/node/${l.to_id}`}>{l.peer.title}</Link> : <span className="mono">{l.to_id}</span>}
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}

export function InboxPage({ params }: { params: URLSearchParams }) {
  const project = params.get('project') ?? '';
  const kinds = listParam(params, 'kinds');
  const sort = params.get('sort') ?? 'created_at';
  const q = { project, kinds, sort, limit: PAGE };
  const res = useApi<Inbox>('/review', q);
  const [items, setItems] = useState<InboxItem[]>([]);
  const [total, setTotal] = useState(0);
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [cursor, setCursor] = useState<string | null>(null);
  const [sel, setSel] = useState(0);
  const [checked, setChecked] = useState<Set<string>>(new Set());
  const [modal, setModal] = useState<'edit' | 'merge' | 'help' | null>(null);
  const [busy, setBusy] = useState(false);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!res.data) return;
    setItems(res.data.items);
    setTotal(res.data.total);
    setCounts(res.data.counts);
    setCursor(res.data.next_cursor);
    setSel(0);
    setChecked(new Set());
  }, [res.data]);

  const current = items[sel] ?? null;

  const loadMore = async () => {
    if (!cursor) return;
    try {
      const more = await api.get<Inbox>('/review', { ...q, cursor });
      setItems((xs) => [...xs, ...more.items]);
      setCursor(more.next_cursor);
    } catch (e) {
      toast(toApiError(e).message, 'err');
    }
  };

  /** Drops handled drafts from the list and keeps the selection in place. */
  const drop = (ids: string[]) => {
    const gone = new Set(ids);
    const removed = items.filter((x) => gone.has(x.draft.id));
    setItems((xs) => xs.filter((x) => !gone.has(x.draft.id)));
    setTotal((t) => t - removed.length);
    setCounts((c) => {
      const n = { ...c };
      removed.forEach((x) => (n[x.draft.kind] = Math.max(0, (n[x.draft.kind] ?? 1) - 1)));
      return n;
    });
    setChecked((s) => new Set([...s].filter((id) => !gone.has(id))));
    setSel((i) => Math.min(i, Math.max(0, items.length - removed.length - 1)));
    window.dispatchEvent(new Event('drafts-changed'));
  };

  const run = async (label: string, fn: () => Promise<unknown>, ids: string[]) => {
    if (busy) return;
    setBusy(true);
    try {
      await fn();
      drop(ids);
      toast(label);
    } catch (e) {
      const err = toApiError(e);
      toast(`${err.body.code}: ${err.message}`, 'err');
      if (err.status === 409) drop(ids);
    } finally {
      setBusy(false);
    }
  };

  const approve = (it: InboxItem, patch?: Record<string, unknown>) =>
    run(`Approved: ${it.draft.title}`, () =>
      api.post<ReviewOutcome>(`/review/${it.draft.id}:approve`, patch && Object.keys(patch).length ? { patch, reason: 'edited in inbox' } : {}),
    [it.draft.id]);
  const reject = (it: InboxItem) =>
    run(`Rejected: ${it.draft.title}`, () => api.post(`/review/${it.draft.id}:reject`, { reason: 'rejected in inbox' }), [it.draft.id]);
  const merge = (it: InboxItem, into: string, reason: string) =>
    run(`Merged: ${it.draft.title}`, () => api.post<ReviewOutcome>(`/review/${it.draft.id}:merge`, { into_id: into, reason }), [it.draft.id]);
  const bulk = async (approveAll: boolean) => {
    const ids = [...checked];
    if (!ids.length || busy) return;
    setBusy(true);
    try {
      const r = await api.post<BulkOutcome>(approveAll ? '/review:approve' : '/review:reject', {
        ids, reason: approveAll ? 'bulk approve in inbox' : 'bulk reject in inbox',
      });
      drop(r.results.filter((x) => x.ok || x.error?.code === 'conflict').map((x) => x.draft_id));
      const okN = approveAll ? r.approved : r.rejected;
      toast(`${approveAll ? 'Approved' : 'Rejected'} ${okN ?? 0}${r.failed ? `, ${r.failed} failed` : ''}`, r.failed ? 'err' : 'ok');
    } catch (e) {
      toast(toApiError(e).message, 'err');
    } finally {
      setBusy(false);
    }
  };

  // Keyboard control (a / e / r / m, bulk approve). The handler reads
  // the selection from a ref so that keys pressed faster than a re-render
  // act on the draft the user just moved to.
  const selRef = useRef(sel);
  selRef.current = Math.min(selRef.current, Math.max(0, items.length - 1));
  useEffect(() => {
    selRef.current = sel;
  }, [sel]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (modal || isTyping(e) || e.metaKey || e.ctrlKey || e.altKey) return;
      const move = (n: number) => {
        selRef.current = Math.max(0, Math.min(n, items.length - 1));
        setSel(selRef.current);
      };
      const it = items[selRef.current];
      // Shift+A / Shift+R act on the selection; some keyboards report "a".
      const key = e.shiftKey && /^[ar]$/i.test(e.key) ? e.key.toUpperCase() : e.key;
      switch (key) {
        case 'j':
        case 'ArrowDown':
          move(selRef.current + 1);
          break;
        case 'k':
        case 'ArrowUp':
          move(selRef.current - 1);
          break;
        case 'a':
          if (it) approve(it);
          break;
        case 'e':
          if (it) setModal('edit');
          break;
        case 'r':
          if (it) reject(it);
          break;
        case 'm':
          if (it) setModal('merge');
          break;
        case 'x':
          if (it)
            setChecked((s) => {
              const n = new Set(s);
              if (n.has(it.draft.id)) n.delete(it.draft.id);
              else n.add(it.draft.id);
              return n;
            });
          break;
        case '*':
          setChecked((s) => (s.size === items.length ? new Set() : new Set(items.map((x) => x.draft.id))));
          break;
        case 'A':
          bulk(true);
          break;
        case 'R':
          bulk(false);
          break;
        case 'o':
          if (it) navigate(`/node/${it.draft.id}`);
          break;
        case '?':
          setModal('help');
          break;
        default:
          return;
      }
      e.preventDefault();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  useEffect(() => {
    // Scroll the list only (scrollIntoView would also scroll the page).
    const list = listRef.current;
    const el = list?.querySelector<HTMLElement>('.inbox-item.sel');
    if (!list || !el) return;
    if (el.offsetTop < list.scrollTop) list.scrollTop = el.offsetTop;
    else if (el.offsetTop + el.offsetHeight > list.scrollTop + list.clientHeight) list.scrollTop = el.offsetTop + el.offsetHeight - list.clientHeight;
  }, [sel, items]);

  const kindOptions = useMemo(() => Object.keys(counts).filter((k) => counts[k] > 0 || kinds.includes(k)).sort(), [counts]);

  return (
    <div className="page full">
      <div className="page-head">
        <h1>Inbox</h1>
        <span className="sub">{total} draft{total === 1 ? '' : 's'} waiting for review</span>
        <span className="spacer" />
        <span className="hotkeys">
          <span><kbd>j</kbd>/<kbd>k</kbd> move</span>
          <span><kbd>a</kbd> approve</span>
          <span><kbd>e</kbd> edit</span>
          <span><kbd>r</kbd> reject</span>
          <span><kbd>m</kbd> merge</span>
          <span><kbd>x</kbd> select</span>
          <span><kbd>?</kbd> help</span>
        </span>
      </div>
      <div className="toolbar">
        <ProjectSelect value={project} onChange={(v) => setParams({ project: v })} />
        <select className="input" value={sort} onChange={(e) => setParams({ sort: (e.target as HTMLSelectElement).value === 'created_at' ? '' : (e.target as HTMLSelectElement).value })} aria-label="Sort">
          <option value="created_at">Oldest first</option>
          <option value="confidence">Highest confidence first</option>
        </select>
        <Chips
          label="Kind"
          options={kindOptions.map((k) => k)}
          value={kinds}
          colors={KIND_COLORS}
          onChange={(v) => setParams({ kinds: v })}
        />
        <span className="muted small">{kindOptions.map((k) => `${k} ${counts[k]}`).join(' · ')}</span>
        <span className="spacer" />
        <button className="btn" disabled={!checked.size || busy} onClick={() => bulk(false)} title="Shift+R">
          Reject selected ({checked.size})
        </button>
        <button className="btn primary" disabled={!checked.size || busy} onClick={() => bulk(true)} title="Shift+A">
          Approve selected ({checked.size})
        </button>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {res.loading && !items.length ? (
        <Spinner />
      ) : !items.length ? (
        <Empty>Inbox zero: no drafts{kinds.length || project ? ' match the filters' : ''}.</Empty>
      ) : (
        <div className="inbox" style={{ flex: 1, minHeight: 0 }}>
          <div className="card inbox-list" ref={listRef} role="listbox" aria-label="Drafts">
            {items.map((it, i) => (
              <div
                key={it.draft.id}
                className={`inbox-item ${i === sel ? 'sel' : ''}`}
                role="option"
                aria-selected={i === sel}
                onClick={() => setSel(i)}
              >
                <input
                  type="checkbox"
                  checked={checked.has(it.draft.id)}
                  aria-label="Select for bulk actions"
                  onClick={(e) => e.stopPropagation()}
                  onChange={() =>
                    setChecked((s) => {
                      const n = new Set(s);
                      if (n.has(it.draft.id)) n.delete(it.draft.id);
                      else n.add(it.draft.id);
                      return n;
                    })
                  }
                />
                <div>
                  <div className="title">{it.draft.title}</div>
                  <div className="meta">
                    <KindBadge kind={it.draft.kind} />
                    <span>{it.draft.project ?? 'global'}</span>
                    <Confidence v={it.draft.confidence} />
                    {it.update_of && <span className="badge muted">update</span>}
                    {it.duplicates.length > 0 && <span className="badge err">{it.duplicates.length} dup</span>}
                  </div>
                </div>
              </div>
            ))}
            {cursor && (
              <div style={{ padding: '8px' }}>
                <button className="btn small" onClick={loadMore}>Load more</button>
              </div>
            )}
          </div>
          <div className="card inbox-detail">
            {current && <Detail item={current} />}
            {current && (
              <div className="row" style={{ marginTop: '16px', borderTop: '1px solid var(--border)', paddingTop: '12px' }}>
                <button className="btn primary" disabled={busy} onClick={() => approve(current)}>Approve <kbd>a</kbd></button>
                <button className="btn" disabled={busy} onClick={() => setModal('edit')}>Edit + approve <kbd>e</kbd></button>
                <button className="btn" disabled={busy} onClick={() => setModal('merge')}>Merge into… <kbd>m</kbd></button>
                <button className="btn danger" disabled={busy} onClick={() => reject(current)}>Reject <kbd>r</kbd></button>
              </div>
            )}
          </div>
        </div>
      )}
      {modal === 'edit' && current && (
        <EditModal
          item={current}
          onClose={() => setModal(null)}
          onSave={(patch) => {
            setModal(null);
            approve(current, patch);
          }}
        />
      )}
      {modal === 'merge' && current && (
        <MergeModal
          item={current}
          onClose={() => setModal(null)}
          onMerge={(into, reason) => {
            setModal(null);
            merge(current, into, reason);
          }}
        />
      )}
      {modal === 'help' && <HelpModal onClose={() => setModal(null)} />}
    </div>
  );
}
