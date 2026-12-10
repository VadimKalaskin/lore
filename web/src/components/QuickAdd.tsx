// Quick capture of plans, promises, decisions and notes:
// `n` anywhere or the "+" button in the header. Saves through POST /nodes as
// active right away; Enter submits.
import { useEffect, useState } from 'preact/hooks';
import { api, type CommitmentBoard, type Direction, type Peer, type WriteResult } from '../api';
import { Link, Modal, ProjectSelect, isTyping, navigate, toApiError, toast } from '../lib';

type QuickKind = 'plan' | 'commitment' | 'decision' | 'note';

const KINDS: { kind: QuickKind; label: string; hint: string }[] = [
  { kind: 'commitment', label: 'Promise', hint: 'Send Aidos the Q3 report' },
  { kind: 'plan', label: 'Plan', hint: 'Move push to FCM v1' },
  { kind: 'decision', label: 'Decision', hint: 'Keep WS actions as a contract' },
  { kind: 'note', label: 'Note', hint: 'Redis is only a cache' },
];

/** Fired after a quick-add write so open screens can refresh. */
export const NODES_CHANGED = 'nodes-changed';

function lastKind(): QuickKind {
  try {
    const k = localStorage.getItem('quickadd.kind');
    if (KINDS.some((x) => x.kind === k)) return k as QuickKind;
  } catch {
    // Storage unavailable: default below.
  }
  return 'commitment';
}

/** Opens the quick-add dialog on `n` and on the `quick-add` event. */
export function QuickAddHost() {
  const [open, setOpen] = useState<{ kind?: QuickKind } | null>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'n' || isTyping(e) || e.metaKey || e.ctrlKey || e.altKey) return;
      if (document.querySelector('.modal')) return;
      e.preventDefault();
      setOpen({});
    };
    const onOpen = (e: Event) => setOpen({ kind: (e as CustomEvent<QuickKind | undefined>).detail });
    window.addEventListener('keydown', onKey);
    window.addEventListener('quick-add', onOpen);
    return () => {
      window.removeEventListener('keydown', onKey);
      window.removeEventListener('quick-add', onOpen);
    };
  }, []);
  return open ? <QuickAdd initialKind={open.kind} onClose={() => setOpen(null)} /> : null;
}

export function openQuickAdd(kind?: QuickKind) {
  window.dispatchEvent(new CustomEvent('quick-add', { detail: kind }));
}

function QuickAdd(props: { initialKind?: QuickKind; onClose: () => void }) {
  const [kind, setKind] = useState<QuickKind>(props.initialKind ?? lastKind());
  const [title, setTitle] = useState('');
  const [due, setDue] = useState('');
  const [to, setTo] = useState('');
  const [direction, setDirection] = useState<Direction>('i_owe');
  const [project, setProject] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [dups, setDups] = useState<Peer[] | null>(null);
  const [people, setPeople] = useState<string[]>([]);

  useEffect(() => {
    api.get<CommitmentBoard>('/commitments', { status: 'all', limit: 1 }).then((b) => setPeople(b.counterparties), () => setPeople([]));
  }, []);

  const pick = (k: QuickKind) => {
    setKind(k);
    setError(null);
    setDups(null);
  };

  const save = async (force = false) => {
    if (busy) return;
    if (!title.trim()) return setError('Write what it is.');
    if (kind === 'commitment' && !to.trim()) return setError(direction === 'i_owe' ? 'Whom did you promise?' : 'Who promised it?');
    const attrs: Record<string, unknown> = {};
    if (kind === 'plan' && due) attrs.due = due;
    if (kind === 'commitment') Object.assign(attrs, { counterparty: to.trim(), direction, ...(due ? { due } : {}) });
    setBusy(true);
    setError(null);
    try {
      const res = await api.post<WriteResult>('/nodes', { kind, title: title.trim(), body: '', project: project || undefined, attrs, force });
      if (res.duplicate_candidates?.length) {
        setDups(res.duplicate_candidates);
        return;
      }
      window.dispatchEvent(new Event(NODES_CHANGED));
      try {
        // `n` opens the dialog with the type saved last.
        localStorage.setItem('quickadd.kind', kind);
      } catch {
        // Not remembered; harmless.
      }
      const label = KINDS.find((k) => k.kind === kind)!.label;
      toast(`${label} saved: ${title.trim()}`);
      props.onClose();
    } catch (e) {
      setError(toApiError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const hint = KINDS.find((k) => k.kind === kind)!.hint;
  return (
    <Modal title="Quick add" onClose={props.onClose}>
      <form
        class="form quick-add"
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
      >
        <div class="seg" role="radiogroup" aria-label="Type">
          {KINDS.map((k) => (
            <button
              key={k.kind}
              type="button"
              role="radio"
              aria-checked={kind === k.kind}
              class={`seg-btn ${kind === k.kind ? 'on' : ''}`}
              onClick={() => pick(k.kind)}
            >
              {k.label}
            </button>
          ))}
        </div>
        <label>
          {kind === 'commitment' ? 'What' : 'Title'}
          <input
            class="input"
            autofocus
            value={title}
            placeholder={hint}
            onInput={(e) => setTitle((e.target as HTMLInputElement).value)}
          />
        </label>
        {kind === 'commitment' && (
          <div class="row">
            <div class="seg small" role="radiogroup" aria-label="Direction">
              <button type="button" role="radio" aria-checked={direction === 'i_owe'} class={`seg-btn ${direction === 'i_owe' ? 'on' : ''}`} onClick={() => setDirection('i_owe')}>
                I promised
              </button>
              <button type="button" role="radio" aria-checked={direction === 'owed_to_me'} class={`seg-btn ${direction === 'owed_to_me' ? 'on' : ''}`} onClick={() => setDirection('owed_to_me')}>
                Promised to me
              </button>
            </div>
            <input
              class="input grow"
              list="quickadd-people"
              value={to}
              placeholder={direction === 'i_owe' ? 'to whom' : 'who'}
              aria-label={direction === 'i_owe' ? 'To whom' : 'Who'}
              onInput={(e) => setTo((e.target as HTMLInputElement).value)}
            />
            <datalist id="quickadd-people">
              {people.map((p) => <option key={p} value={p} />)}
            </datalist>
          </div>
        )}
        <div class="row">
          {(kind === 'commitment' || kind === 'plan') && (
            <label class="inline">
              Due
              <input class="input" type="date" value={due} onInput={(e) => setDue((e.target as HTMLInputElement).value)} />
            </label>
          )}
          <label class="inline">
            Project
            <ProjectSelect value={project} onChange={setProject} allLabel="global" />
          </label>
        </div>
        {error && <div class="error-box">{error}</div>}
        {dups && (
          <div class="warn-box">
            Similar {kind} already exists:{' '}
            {dups.map((d, i) => (
              <span key={d.id}>
                {i > 0 && ', '}
                <Link href={`/node/${d.id}`}>{d.title}</Link>
              </span>
            ))}
            . <button type="button" class="btn small" onClick={() => save(true)}>Save anyway</button>
          </div>
        )}
        <div class="actions">
          <span class="muted small">
            <kbd>Enter</kbd> save · <kbd>Esc</kbd> close · saved as active
          </span>
          <span class="spacer" />
          {kind === 'commitment' && (
            <button type="button" class="btn ghost small" onClick={() => (props.onClose(), navigate('/plans?tab=promises'))}>
              All promises
            </button>
          )}
          <button class="btn primary" type="submit" disabled={busy}>
            Save
          </button>
        </div>
      </form>
    </Modal>
  );
}
