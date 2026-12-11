// Promises tab of the Plans screen: commitments grouped
// by due date, done with one key, filtered by direction and counterparty.
import { useEffect, useMemo, useRef, useState } from 'react';
import { api, type Commitment, type CommitmentBoard } from '../api';
import { Empty, ErrorBox, Link, ProjectSelect, Spinner, fmtDate, isTyping, navigate, setParams, toApiError, toast, useApi } from '../lib';
import { NODES_CHANGED, openQuickAdd } from '../components/QuickAdd';

const GROUPS: Record<string, string> = {
  overdue: 'Overdue',
  this_week: 'This week',
  later: 'Later',
  no_due: 'No due date',
  done: 'Done',
};
const DONE_SHOWN = 15;

export function PromisesView({ params }: { params: URLSearchParams }) {
  const direction = params.get('direction') ?? '';
  const counterparty = params.get('counterparty') ?? '';
  const project = params.get('project') ?? '';
  const res = useApi<CommitmentBoard>('/commitments', { direction, counterparty, project });
  // The selection follows the promise, not its position: marking one done
  // moves it to the Done group and a second `x` reopens it.
  const [selId, setSelId] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [allDone, setAllDone] = useState(false);

  useEffect(() => {
    window.addEventListener(NODES_CHANGED, res.reload);
    return () => window.removeEventListener(NODES_CHANGED, res.reload);
  }, [res.reload]);

  const groups = useMemo(
    () =>
      (res.data?.groups ?? []).map((g) => ({
        ...g,
        shown: g.group === 'done' && !allDone ? g.items.slice(0, DONE_SHOWN) : g.items,
      })),
    [res.data, allDone],
  );
  const flat = useMemo(() => groups.flatMap((g) => g.shown), [groups]);
  const sel = Math.max(0, flat.findIndex((c) => c.id === selId));

  /** Marks a promise done, or reopens a done/cancelled one. */
  const toggle = async (c: Commitment) => {
    const next = c.commitment_status === 'open' ? 'done' : 'open';
    setBusy(c.id);
    try {
      await api.patch(`/nodes/${c.id}`, {
        patch: { attrs: { commitment_status: next } },
        reason: `promises: ${c.commitment_status} → ${next}`,
        expected_version: c.version,
      });
      toast(next === 'done' ? `Done: ${c.title}` : `Reopened: ${c.title}`);
    } catch (e) {
      const err = toApiError(e);
      toast(err.body.code === 'version_conflict' ? 'The promise changed meanwhile; reloaded.' : err.message, 'err');
    } finally {
      setBusy(null);
      // Reloads this list (listener above) and the overdue badge of the tab.
      window.dispatchEvent(new Event(NODES_CHANGED));
    }
  };

  // Keys can arrive faster than effects re-run, so the handler reads the
  // latest list and selection from a ref instead of a stale closure.
  const live = useRef({ flat, sel, busy, toggle });
  live.current = { flat, sel, busy, toggle };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (isTyping(e) || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('.modal')) return;
      const { flat, sel, busy, toggle } = live.current;
      const cur = flat[sel];
      const go = (i: number) => {
        const next = flat[Math.max(0, Math.min(i, flat.length - 1))];
        if (!next) return;
        live.current.sel = flat.indexOf(next);
        setSelId(next.id);
      };
      if (e.key === 'j' || e.key === 'ArrowDown') {
        e.preventDefault();
        go(sel + 1);
      } else if (e.key === 'k' || e.key === 'ArrowUp') {
        e.preventDefault();
        go(sel - 1);
      } else if (e.key === 'x' && cur && busy === null) {
        e.preventDefault();
        live.current.busy = cur.id;
        setSelId(cur.id);
        toggle(cur);
      } else if ((e.key === 'o' || e.key === 'Enter') && cur) {
        e.preventDefault();
        navigate(`/node/${cur.id}`);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  useEffect(() => {
    document.querySelector('.promise.sel')?.scrollIntoView({ block: 'nearest' });
  }, [selId]);

  const total = res.data?.groups.reduce((n, g) => n + g.items.length, 0) ?? 0;
  return (
    <>
      <div className="toolbar">
        <div className="seg small" role="radiogroup" aria-label="Direction">
          {[
            ['', 'All'],
            ['i_owe', 'I promised'],
            ['owed_to_me', 'Promised to me'],
          ].map(([v, label]) => (
            <button key={v} type="button" role="radio" aria-checked={direction === v} className={`seg-btn ${direction === v ? 'on' : ''}`} onClick={() => setParams({ direction: v })}>
              {label}
            </button>
          ))}
        </div>
        <input
          className="input"
          list="promises-people"
          placeholder="Counterparty"
          aria-label="Filter by counterparty"
          value={counterparty}
          onChange={(e) => setParams({ counterparty: (e.target as HTMLInputElement).value.trim() })}
        />
        <datalist id="promises-people">
          {res.data?.counterparties.map((p) => <option key={p} value={p} />)}
        </datalist>
        <ProjectSelect value={project} onChange={(v) => setParams({ project: v })} />
        <span className="spacer" />
        <span className="hotkeys">
          <span><kbd>j</kbd>/<kbd>k</kbd> move</span>
          <span><kbd>x</kbd> done / reopen</span>
          <span><kbd>o</kbd> open</span>
          <span><kbd>n</kbd> new</span>
        </span>
        <button className="btn primary small" onClick={() => openQuickAdd('commitment')}>+ Promise</button>
      </div>
      <ErrorBox error={res.error} onRetry={res.reload} />
      {res.loading && !res.data && <Spinner />}
      {res.data && total === 0 && (
        <Empty>
          No promises{direction || counterparty || project ? ' match the filters' : ' yet'}. Press <kbd>n</kbd> to add one, or run{' '}
          <code>lore promise add "Send the report" --to Alice --due tomorrow</code>.
        </Empty>
      )}
      {groups.map((g) =>
        g.items.length === 0 ? null : (
          <section key={g.group} className={`promise-group ${g.group}`}>
            <h2>
              {GROUPS[g.group] ?? g.group} <span className="count muted-count">{g.items.length}</span>
            </h2>
            <div className="card">
              {g.shown.map((c) => {
                const i = flat.indexOf(c);
                const closed = c.commitment_status !== 'open';
                return (
                  <div key={c.id} className={`promise ${i === sel ? 'sel' : ''} ${closed ? 'closed' : ''}`} onClick={() => setSelId(c.id)}>
                    <input
                      type="checkbox"
                      checked={closed}
                      disabled={busy === c.id}
                      title={closed ? 'Reopen (x)' : 'Mark done (x)'}
                      aria-label={`${closed ? 'Reopen' : 'Mark done'}: ${c.title}`}
                      onChange={() => toggle(c)}
                    />
                    <div>
                      <div className="what">
                        <Link href={`/node/${c.id}`}>{c.title}</Link>
                      </div>
                      <div className="meta">
                        <span className={`dir ${c.direction}`}>{c.direction === 'i_owe' ? 'I promised' : 'promised to me'}</span>
                        <span>{c.direction === 'i_owe' ? 'to' : 'by'} <strong>{c.counterparty}</strong></span>
                        {c.project && <span>{c.project}</span>}
                        {c.commitment_status === 'cancelled' && <span>cancelled</span>}
                        {c.origin !== 'manual' && <span>from {c.origin}</span>}
                      </div>
                    </div>
                    <div className={`small ${c.overdue ? 'overdue' : 'muted'}`}>
                      {c.commitment_status === 'done' && c.done_at
                        ? `done ${fmtDate(c.done_at)}`
                        : c.due
                          ? `${c.overdue ? 'was due' : 'due'} ${fmtDate(c.due)}`
                          : ''}
                    </div>
                  </div>
                );
              })}
            </div>
            {g.group === 'done' && g.items.length > DONE_SHOWN && (
              <button className="btn ghost small" onClick={() => setAllDone(!allDone)}>
                {allDone ? 'Show recent only' : `Show all ${g.items.length}`}
              </button>
            )}
          </section>
        ),
      )}
    </>
  );
}
