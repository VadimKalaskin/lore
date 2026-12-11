import { createRoot } from 'react-dom/client';
import { useEffect, useState } from 'react';
import './styles.css';
import { api, type Health } from './api';
import { Link, Toasts, isTyping, navigate, useLocation } from './lib';
import { InboxPage } from './pages/Inbox';
import { SearchPage } from './pages/Search';
import { GraphPage } from './pages/Graph';
import { ProjectsMapPage } from './pages/ProjectsMap';
import { TimelinePage } from './pages/Timeline';
import { ConventionsPage } from './pages/Conventions';
import { PlansPage } from './pages/Plans';
import { HealthPage } from './pages/Health';
import { NodePage } from './pages/Node';
import { QuickAddHost, openQuickAdd } from './components/QuickAdd';

const NAV = [
  { path: '/inbox', label: 'Inbox', key: 'i' },
  { path: '/search', label: 'Search', key: 's' },
  { path: '/graph', label: 'Graph', key: 'g' },
  { path: '/projects', label: 'Projects map', key: 'p' },
  { path: '/timeline', label: 'Timeline', key: 't' },
  { path: '/conventions', label: 'Conventions', key: 'c' },
  { path: '/plans', label: 'Plans', key: 'k' },
  { path: '/health', label: 'Health', key: 'h' },
];

type Theme = 'light' | 'dark' | 'auto';

function readTheme(): Theme {
  try {
    const t = localStorage.getItem('theme');
    if (t === 'light' || t === 'dark') return t;
  } catch {
    // Storage may be unavailable; fall back to the system theme.
  }
  return 'auto';
}

function applyTheme(t: Theme) {
  const dark = t === 'dark' || (t === 'auto' && matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
}

function ThemeToggle() {
  const [theme, setTheme] = useState<Theme>(readTheme);
  useEffect(() => {
    applyTheme(theme);
    const mq = matchMedia('(prefers-color-scheme: dark)');
    const on = () => applyTheme(theme);
    mq.addEventListener('change', on);
    return () => mq.removeEventListener('change', on);
  }, [theme]);
  const next: Theme = theme === 'auto' ? 'dark' : theme === 'dark' ? 'light' : 'auto';
  const label = { auto: '◐ Auto', dark: '☾ Dark', light: '☀ Light' }[theme];
  return (
    <button
      className="btn ghost small"
      title={`Theme: ${theme} (click for ${next})`}
      onClick={() => {
        setTheme(next);
        try {
          if (next === 'auto') localStorage.removeItem('theme');
          else localStorage.setItem('theme', next);
        } catch {
          // Ignore: the theme just will not persist.
        }
      }}
    >
      {label}
    </button>
  );
}

function HealthBadge() {
  const [h, setH] = useState<Health | null>(null);
  const [down, setDown] = useState(false);
  useEffect(() => {
    let alive = true;
    const poll = () =>
      api.get<Health>('/health').then(
        (r) => alive && (setH(r), setDown(false)),
        () => alive && setDown(true),
      );
    poll();
    const t = setInterval(poll, 30000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, []);
  const degraded = h && (h.status !== 'ok' || h.ollama === 'down' || h.extractor === 'down');
  const state = down ? 'down' : h && !degraded ? 'ok' : h ? 'warn' : 'unknown';
  const title = down
    ? 'Daemon unreachable'
    : h
      ? `db: ${h.db} · ollama: ${h.ollama} · extractor: ${h.extractor} · ${h.version}`
      : 'Checking…';
  return (
    <Link href="/health" className={`health-dot ${state}`} title={title}>
      <span className="dot" /> {down ? 'offline' : h ? h.version : '…'}
    </Link>
  );
}

function DraftCount() {
  const [n, setN] = useState<number | null>(null);
  const { path } = useLocation();
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const on = () => setTick((t) => t + 1);
    window.addEventListener('drafts-changed', on);
    return () => window.removeEventListener('drafts-changed', on);
  }, []);
  useEffect(() => {
    api.get<{ total: number }>('/review', { limit: 1 }).then((r) => setN(r.total), () => setN(null));
  }, [path, tick]);
  return n ? <span className="count">{n}</span> : null;
}

function Shell() {
  const { path, params } = useLocation();
  // g + letter jumps between screens (like GitHub).
  useEffect(() => {
    let pending = false;
    let timer = 0;
    const onKey = (e: KeyboardEvent) => {
      if (isTyping(e) || e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === '/' && !location.pathname.startsWith('/search')) {
        e.preventDefault();
        navigate('/search');
        return;
      }
      if (pending) {
        pending = false;
        clearTimeout(timer);
        const n = NAV.find((x) => x.key === e.key);
        if (n) {
          e.preventDefault();
          navigate(n.path);
        }
        return;
      }
      if (e.key === 'g') {
        pending = true;
        timer = window.setTimeout(() => (pending = false), 1200);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  let page;
  if (path === '/' || path.startsWith('/inbox')) page = <InboxPage params={params} />;
  else if (path.startsWith('/search')) page = <SearchPage params={params} />;
  else if (path.startsWith('/graph')) page = <GraphPage params={params} />;
  else if (path.startsWith('/projects')) page = <ProjectsMapPage params={params} />;
  else if (path.startsWith('/timeline')) page = <TimelinePage params={params} />;
  else if (path.startsWith('/conventions')) page = <ConventionsPage params={params} />;
  else if (path.startsWith('/plans')) page = <PlansPage params={params} />;
  else if (path.startsWith('/health')) page = <HealthPage params={params} />;
  else if (path.startsWith('/node/')) page = <NodePage id={decodeURIComponent(path.slice('/node/'.length))} params={params} />;
  else page = <div className="page"><h1>Not found</h1><p><Link href="/inbox">Go to the inbox</Link></p></div>;

  const current = path === '/' ? '/inbox' : path;
  return (
    <div className="shell">
      <header className="topbar">
        <Link href="/inbox" className="brand">
          <span className="logo" aria-hidden="true" /> Lore
        </Link>
        <nav aria-label="Screens">
          {NAV.map((n) => (
            <Link key={n.path} href={n.path} className={current.startsWith(n.path) ? 'active' : ''} title={`${n.label} (g ${n.key})`}>
              {n.label}
              {n.path === '/inbox' && <DraftCount />}
            </Link>
          ))}
        </nav>
        <div className="topbar-right">
          <button className="btn primary small quick-add-btn" title="Quick add a promise, plan, decision or note (n)" onClick={() => openQuickAdd()}>
            + Add
          </button>
          <HealthBadge />
          <ThemeToggle />
        </div>
      </header>
      <main>{page}</main>
      <Toasts />
      <QuickAddHost />
    </div>
  );
}

applyTheme(readTheme());
createRoot(document.getElementById('app')!).render(<Shell />);
