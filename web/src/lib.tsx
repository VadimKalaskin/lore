// Shared plumbing: routing, data hooks, formatting and small components.
import type { CSSProperties, MouseEvent, ReactNode } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { marked } from 'marked';
import DOMPurify from 'dompurify';
import { ApiError, KIND_COLORS, type Kind, type Query, type Status, api } from './api';

// ---- routing (History API; the daemon serves index.html for unknown paths) ----

type Listener = () => void;
const listeners = new Set<Listener>();

export function navigate(to: string, replace = false) {
  if (to === location.pathname + location.search) return;
  if (replace) history.replaceState(null, '', to);
  else history.pushState(null, '', to);
  listeners.forEach((l) => l());
}

window.addEventListener('popstate', () => listeners.forEach((l) => l()));

export function useLocation(): { path: string; params: URLSearchParams } {
  const [, force] = useState(0);
  useEffect(() => {
    const l = () => force((n) => n + 1);
    listeners.add(l);
    return () => void listeners.delete(l);
  }, []);
  return { path: location.pathname, params: new URLSearchParams(location.search) };
}

/** Replaces the query string of the current route (filters live in the URL). */
export function setParams(q: Query) {
  const p = new URLSearchParams(location.search);
  for (const [k, v] of Object.entries(q)) {
    if (v === undefined || v === null || v === '' || v === false || (Array.isArray(v) && !v.length)) p.delete(k);
    else p.set(k, Array.isArray(v) ? v.join(',') : String(v));
  }
  const s = p.toString();
  navigate(location.pathname + (s ? `?${s}` : ''), true);
}

export function listParam(p: URLSearchParams, name: string): string[] {
  return (p.get(name) ?? '').split(',').filter(Boolean);
}

export function Link(props: { href: string; className?: string; title?: string; children: ReactNode }) {
  const onClick = (e: MouseEvent<HTMLAnchorElement>) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
    e.preventDefault();
    navigate(props.href);
  };
  return (
    <a href={props.href} className={props.className} title={props.title} onClick={onClick}>
      {props.children}
    </a>
  );
}

// ---- data ----

export interface Loaded<T> {
  data: T | null;
  error: ApiError | null;
  loading: boolean;
  reload: () => void;
  setData: (d: T) => void;
}

/** Fetches a GET endpoint; re-fetches when the path or query changes. */
export function useApi<T>(path: string | null, q: Query = {}): Loaded<T> {
  const key = path === null ? null : path + JSON.stringify(q);
  const [state, setState] = useState<{ data: T | null; error: ApiError | null; loading: boolean }>({
    data: null, error: null, loading: path !== null,
  });
  const [tick, setTick] = useState(0);
  const seq = useRef(0);
  useEffect(() => {
    if (path === null) return;
    const my = ++seq.current;
    setState((s) => ({ ...s, loading: true }));
    api.get<T>(path, q).then(
      (data) => my === seq.current && setState({ data, error: null, loading: false }),
      (error) => my === seq.current && setState({ data: null, error: toApiError(error), loading: false }),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, tick]);
  const reload = useCallback(() => setTick((t) => t + 1), []);
  const setData = useCallback((data: T) => setState({ data, error: null, loading: false }), []);
  return { ...state, reload, setData };
}

export function toApiError(e: unknown): ApiError {
  if (e instanceof ApiError) return e;
  return new ApiError(0, { code: 'network', message: e instanceof Error ? e.message : String(e) });
}

// ---- toasts ----

interface Toast { id: number; text: string; kind: 'ok' | 'err' }
const toastListeners = new Set<(t: Toast[]) => void>();
let toasts: Toast[] = [];
let toastSeq = 0;

export function toast(text: string, kind: 'ok' | 'err' = 'ok') {
  const t = { id: ++toastSeq, text, kind };
  toasts = [...toasts, t];
  toastListeners.forEach((l) => l(toasts));
  setTimeout(() => {
    toasts = toasts.filter((x) => x.id !== t.id);
    toastListeners.forEach((l) => l(toasts));
  }, kind === 'err' ? 7000 : 3500);
}

export function Toasts() {
  const [list, setList] = useState<Toast[]>(toasts);
  useEffect(() => {
    toastListeners.add(setList);
    return () => void toastListeners.delete(setList);
  }, []);
  return (
    <div className="toasts" role="status" aria-live="polite">
      {list.map((t) => (
        <div key={t.id} className={`toast ${t.kind}`}>{t.text}</div>
      ))}
    </div>
  );
}

// ---- formatting ----

export function fmtTime(s: string | null | undefined): string {
  if (!s) return '—';
  const d = new Date(s);
  return d.toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

export function fmtDate(s: string | null | undefined): string {
  if (!s) return '—';
  return new Date(s).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

export function ago(s: string | null | undefined): string {
  if (!s) return '—';
  const sec = (Date.now() - new Date(s).getTime()) / 1000;
  if (sec < 60) return 'just now';
  if (sec < 3600) return `${Math.round(sec / 60)} min ago`;
  if (sec < 86400) return `${Math.round(sec / 3600)} h ago`;
  return `${Math.round(sec / 86400)} d ago`;
}

export function shortId(id: string): string {
  return id.slice(-8);
}

// ---- small components ----

export function KindBadge({ kind }: { kind: Kind | string }) {
  const c = KIND_COLORS[kind as Kind] ?? '#888';
  return (
    <span className="badge kind" style={{ '--c': c } as CSSProperties}>
      {kind}
    </span>
  );
}

export function StatusBadge({ status }: { status: Status | string }) {
  if (status === 'active') return null;
  return <span className={`badge status-${status}`}>{status}</span>;
}

export function Spinner({ label = 'Loading…' }: { label?: string }) {
  return (
    <div className="spinner" role="status">
      <span className="dot" /> {label}
    </div>
  );
}

export function ErrorBox({ error, onRetry }: { error: ApiError | null; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <div className="error-box" role="alert">
      <strong>{error.body.code}</strong>: {error.body.message}
      {onRetry && (
        <button className="btn small" onClick={onRetry}>
          Retry
        </button>
      )}
    </div>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <div className="empty">{children}</div>;
}

marked.setOptions({ gfm: true, breaks: true });

export function Markdown({ text, class: cls }: { text: string; class?: string }) {
  const html = useMemo(() => DOMPurify.sanitize(marked.parse(text ?? '', { async: false }) as string), [text]);
  return <div className={`markdown ${cls ?? ''}`} dangerouslySetInnerHTML={{ __html: html }} />;
}

/** Toggle chips for a multi-value filter. */
export function Chips(props: {
  options: string[];
  value: string[];
  onChange: (v: string[]) => void;
  colors?: Record<string, string>;
  label?: string;
}) {
  return (
    <div className="chips" role="group" aria-label={props.label}>
      {props.label && <span className="chips-label">{props.label}</span>}
      {props.options.map((o) => {
        const on = props.value.includes(o);
        const c = props.colors?.[o];
        return (
          <button
            key={o}
            type="button"
            className={`chip ${on ? 'on' : ''}`}
            aria-pressed={on}
            style={c ? ({ '--c': c } as CSSProperties) : undefined}
            onClick={() => props.onChange(on ? props.value.filter((x) => x !== o) : [...props.value, o])}
          >
            {o}
          </button>
        );
      })}
    </div>
  );
}

export function Modal(props: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  // autoFocus only works on page load; focus the first field (or the
  // field marked autofocus) when the dialog opens.
  useEffect(() => {
    const el = box.current?.querySelector<HTMLElement>('[autofocus], input:not([type=radio]):not([type=checkbox]), textarea, select');
    el?.focus();
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        props.onClose();
      }
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [props.onClose]);
  return (
    <div className="modal-backdrop" onClick={(e) => e.target === e.currentTarget && props.onClose()}>
      <div ref={box} className={`modal ${props.wide ? 'wide' : ''}`} role="dialog" aria-modal="true" aria-label={props.title}>
        <header>
          <h2>{props.title}</h2>
          <button className="btn ghost" onClick={props.onClose} aria-label="Close">
            ✕
          </button>
        </header>
        {props.children}
      </div>
    </div>
  );
}

/** True when a key event comes from a text field (hotkeys must ignore it). */
export function isTyping(e: KeyboardEvent): boolean {
  const t = e.target as HTMLElement | null;
  if (!t) return false;
  // A focused checkbox or radio (after a click) takes no text input.
  if (t instanceof HTMLInputElement && (t.type === 'checkbox' || t.type === 'radio')) return false;
  return t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName);
}

/** Projects for selectors, cached for the session. */
let projectsCache: Promise<{ slug: string; id: string }[]> | null = null;
export function useProjects(): { slug: string; id: string }[] {
  const [list, setList] = useState<{ slug: string; id: string }[]>([]);
  useEffect(() => {
    projectsCache ??= api
      .get<{ items: { slug: string; id: string }[] }>('/projects')
      .then((r) => r.items.map((p) => ({ slug: p.slug, id: p.id })))
      .catch(() => {
        projectsCache = null;
        return [];
      });
    projectsCache.then(setList);
  }, []);
  return list;
}

export function ProjectSelect(props: { value: string; onChange: (v: string) => void; allLabel?: string }) {
  const projects = useProjects();
  return (
    <select className="input" value={props.value} onChange={(e) => props.onChange((e.target as HTMLSelectElement).value)} aria-label="Project">
      <option value="">{props.allLabel ?? 'All projects'}</option>
      {projects.map((p) => (
        <option key={p.id} value={p.slug}>
          {p.slug}
        </option>
      ))}
    </select>
  );
}

export function prettyValue(v: unknown): string {
  if (v === null || v === undefined) return '—';
  if (typeof v === 'string') return v;
  return JSON.stringify(v, null, 1);
}
