// Typed client for the daemon's REST API (contract: docs/api.md).

export type Kind =
  | 'project' | 'component' | 'decision' | 'convention' | 'plan' | 'commitment' | 'change'
  | 'note' | 'term' | 'ticket' | 'commit' | 'source';
export type Status = 'draft' | 'active' | 'superseded' | 'archived' | 'rejected';

export interface ApiErrorBody {
  code: string;
  message: string;
  field?: string;
  details?: Record<string, unknown>;
}

export class ApiError extends Error {
  constructor(public status: number, public body: ApiErrorBody) {
    super(body.message);
  }
}

export interface Peer { id: string; kind: Kind; title: string; status: Status }

export interface Node {
  id: string; kind: Kind; title: string; summary: string; body: string; status: Status;
  project_id: string | null; component_id: string | null; tags: string[];
  attrs: Record<string, unknown>; confidence?: number; evidence?: string; update_of?: string;
  created_by: string; version: number; valid_from: string; valid_to: string | null;
  embedding_status: string; created_at: string; updated_at: string;
}

export interface Edge {
  id?: string; type: string; from_id: string; to_id: string;
  attrs?: Record<string, unknown>; created_by?: string; created_at: string;
}

export interface EdgeView extends Edge { direction: 'in' | 'out'; peer?: Peer }

export interface NodeView { node: Node; project: string | null; edges?: EdgeView[] }

export interface Page<T> { items: T[]; next_cursor: string | null; total: number }

export interface HistoryItem {
  snapshot?: Node;
  version: number; reason: string; changed_by: string; created_at: string; changed_fields: string[];
}

export interface Diff {
  id: string; from: number; to: number;
  fields: { field: string; before: unknown; after: unknown }[];
  attrs: { key: string; before: unknown; after: unknown }[];
  body_diff: string;
}

export interface Meta {
  version: string; kinds: Kind[]; writable_kinds: Kind[]; statuses: Status[]; edge_types: string[];
  categories: string[]; plan_statuses: string[]; change_types: string[]; note_types: string[];
  directions: string[]; commitment_statuses: string[]; origins: string[]; commitment_groups: string[];
  limits: Record<string, number>;
}

export interface SearchHit {
  id: string; kind: Kind; title: string; snippet: string; project: string | null; status: Status; score: number;
}
export interface SearchResult { results: SearchHit[]; degraded: boolean }

export interface GraphNode {
  id: string; kind: Kind; title: string; status: Status; project_id: string | null; component_id: string | null;
  project: string | null; hop: number; degree: number; hidden_neighbors: number;
}
export interface Graph { focus: string; depth: number; nodes: GraphNode[]; edges: Edge[]; truncated: boolean }

export interface TimelineItem {
  id: string; kind: Kind; title: string; status: Status; at: string; end?: string | null; component?: string;
  change_type?: string; breaking?: boolean; affects?: string[];
  plan_status?: string; steps_done?: number; steps_total?: number;
  hash?: string; ticket_keys?: string[]; merge?: boolean;
}
export interface Bucket { start: string; end: string; count: number }
export interface Lane { project: string | null; project_id: string | null; items: TimelineItem[]; commit_buckets: Bucket[] | null }
export interface Timeline { from: string; to: string; bucket: string | null; lanes: Lane[]; truncated: boolean }

export interface InboxItem {
  draft: {
    id: string; kind: Kind; title: string; summary?: string; body: string; status: Status; project: string | null;
    project_id: string | null; component_id: string | null; tags: string[]; attrs: Record<string, unknown>;
    confidence: number | null; evidence: string; created_by: string; created_at: string; update_of: string | null;
    version: number;
  };
  source: { id: string; title: string; uri: string; source_type: string; created_at: string } | null;
  update_of: Node | null;
  duplicates: (Peer & { similarity: number })[];
  links: { type: string; to_id: string; peer: Peer | null }[];
  suggestion: Suggestion | null;
}
export type Verdict = 'approve' | 'reject' | 'merge' | 'rescope' | 'needs_human';
/** The LLM reviewer's verdict on a draft (docs/reviewer.md). */
export interface Suggestion {
  verdict: Verdict; confidence: number; reason: string;
  patch?: { title?: string; summary?: string; body?: string; attrs?: Record<string, unknown> };
  merge_into: string | null; merge_title?: string; rescope_to: string | null;
  model: string; prompt_version: string; created_at: string; applied_at: string | null; applied_by: string | null;
}
export interface InboxReviewer { model: string; mode: 'suggest' | 'auto'; auto_threshold: number; auto_actions: string[] }
export interface Inbox extends Page<InboxItem> {
  counts: Record<string, number>; verdicts: Record<string, number>; reviewer: InboxReviewer | null;
}
export interface ApplyResult { draft_id: string; verdict: Verdict; id: string; status: Status; version?: number; project?: string }
export interface ReopenResult { draft_id: string; status: Status; undone: 'reject' | 'merge' | 'rescope'; project?: string }
export interface AutoReviewItem {
  draft_id: string; title: string; kind: Kind; status: Status; project: string | null; verdict: Verdict;
  confidence: number; reason: string; merge_into: string | null; rescope_to: string | null;
  applied_at: string; applied_by: string; undoable: boolean;
}
export interface AutoReviewHistory { total: number; items: AutoReviewItem[] }

export interface ReviewOutcome { id: string; status: Status; version?: number; draft_id: string }
export interface BulkOutcome {
  results: { draft_id: string; ok: boolean; id?: string; status?: string; error?: ApiErrorBody }[];
  approved?: number; rejected?: number; failed: number;
}

export interface Project {
  id: string; slug: string; title: string; status: Status; paths: string[]; stack: string[]; default_branch: string;
  components: { id: string; path: string; title: string; stack: string[] }[];
  counts: Record<string, number>;
}

export interface MapNode {
  id: string; kind: Kind; slug: string; title: string; project_id: string | null; stack: string[];
  counts: { decision: number; change: number }; affected_by_global: { decision: number; change: number };
}
export interface MapEdge {
  from_id: string; to_id: string; depends_on: boolean;
  affects: { decisions: number; changes: number; breaking_changes: number; last_at: string; node_ids: string[] } | null;
}
export interface ProjectMap { level: string; nodes: MapNode[]; edges: MapEdge[] }

export interface Conflict { category: string; key: string; level: string; ids: string[] }
export interface MatrixItem {
  id: string; title: string; rule: string; enforcement: string; key?: string; level: string;
  state: 'inherited' | 'own' | 'overrides' | 'overridden' | 'component' | 'conditional';
  overrides?: string[]; overridden_by?: string; applies_to_paths?: string[]; component?: string;
}
export interface MatrixCell { inherited: boolean; overridden: boolean; conflict: boolean; items: MatrixItem[]; conflicts: Conflict[] }
export interface MatrixRow { project: string | null; project_id: string | null; cells: Record<string, MatrixCell> }
export interface Matrix { categories: string[]; rows: MatrixRow[]; conflict_count: number }

export interface PlanStep { text: string; done: boolean }
export interface PlanCard {
  id: string; title: string; status: Status; version: number; project: string | null; project_id: string | null;
  component: string | null; goal: string; due: string | null; steps: PlanStep[]; steps_done: number;
  steps_total: number; progress: number; depends_on: Peer[]; overdue: boolean; updated_at: string;
}
export interface PlanBoard { columns: { plan_status: string; plans: PlanCard[]; truncated?: boolean }[] }

export type Direction = 'i_owe' | 'owed_to_me';
export type CommitmentStatus = 'open' | 'done' | 'cancelled';
export interface Commitment {
  id: string; title: string; summary: string; direction: Direction; counterparty: string; due: string | null;
  commitment_status: CommitmentStatus; done_at: string | null; origin: string; overdue: boolean;
  project: string | null; project_id: string | null; version: number; updated_at: string; group?: string;
}
export interface CommitmentBoard {
  groups: { group: string; items: Commitment[] }[];
  counterparties: string[];
  overdue: number;
}

export interface WriteResult {
  id?: string; status?: Status; duplicate_candidates?: Peer[];
}

export interface Health {
  status: string; db: string; version: string; uptime_s: number; ollama: string; extractor: string; reviewer: string;
  ollama_detail?: string; ollama_checked_at?: string; extractor_detail?: string; extractor_checked_at?: string;
  reviewer_detail?: string; reviewer_checked_at?: string;
}

type Section<T> = T | { error: ApiErrorBody };
export function sectionError(v: unknown): ApiErrorBody | null {
  return v && typeof v === 'object' && 'error' in v ? (v as { error: ApiErrorBody }).error : null;
}

export interface HealthReport {
  generated_at: string;
  services: Record<string, string | number>;
  counters: Section<{ nodes: Record<string, Record<string, number>>; edges: Record<string, number>; drafts_pending: number }>;
  embeddings: Section<{ pending: number; done: number; failed: number; oldest_pending_at: string | null }>;
  queues: Section<{ type: string; queued: number; running: number; failed: number; done_24h: number; oldest_queued_at: string | null; last_error: string | null }[]>;
  extractor_budget: Section<{ used_today: number; daily_limit: number } | null>;
  reviewer: Section<{
    type: string; model: string; mode: string; auto_threshold: number; used_today: number; daily_limit: number;
    pending: Record<string, number>;
  } | null>;
  sync: Section<{ project: string; project_id: string; path: string; git: { cursor?: string; updated_at: string } | null; docs: { updated_at: string } | null; stale: boolean }[]>;
  conflicts: Section<{ total: number; items: { category: string; key: string; level: string; project: string | null; nodes: Peer[] }[] }>;
  contradictions: Section<{ total: number; items: { edge_id: string; created_at: string; created_by: string; a: Peer & { project: string | null }; b: Peer & { project: string | null } }[] }>;
  stale_decisions: Section<{ total: number; stale_days: number; items: { id: string; title: string; project: string | null; updated_at: string; age_days: number }[] }>;
  commitments: Section<{ open: number; overdue: number }>;
}

export type Query = Record<string, string | number | boolean | string[] | undefined | null>;

export function qs(q: Query): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) {
    if (v === undefined || v === null || v === '') continue;
    if (Array.isArray(v)) {
      if (v.length) p.set(k, v.join(','));
    } else p.set(k, String(v));
  }
  const s = p.toString();
  return s ? `?${s}` : '';
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = { method, headers: {} };
  if (body !== undefined) {
    init.body = JSON.stringify(body);
    (init.headers as Record<string, string>)['Content-Type'] = 'application/json';
  }
  const res = await fetch(`/api/v1${path}`, init);
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    throw new ApiError(res.status, { code: 'bad_response', message: `HTTP ${res.status}: ${text.slice(0, 200)}` });
  }
  if (!res.ok) {
    const err = (data as { error?: ApiErrorBody })?.error ?? { code: 'http', message: `HTTP ${res.status}` };
    throw new ApiError(res.status, err);
  }
  return data as T;
}

export const api = {
  get: <T>(path: string, q: Query = {}) => request<T>('GET', path + qs(q)),
  post: <T>(path: string, body: unknown = {}) => request<T>('POST', path, body),
  patch: <T>(path: string, body: unknown) => request<T>('PATCH', path, body),
};

export const KIND_COLORS: Record<Kind, string> = {
  project: '#6366f1',
  component: '#8b5cf6',
  decision: '#f59e0b',
  convention: '#10b981',
  plan: '#3b82f6',
  commitment: '#0ea5e9',
  change: '#ef4444',
  note: '#64748b',
  term: '#14b8a6',
  ticket: '#ec4899',
  commit: '#94a3b8',
  source: '#a8a29e',
};
