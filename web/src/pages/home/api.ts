import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import type { ActiveAlert, AlertCycle, Incident, IncidentTitle, RelatedFault, Severity } from '../incidents/api';

/** How one source or asset class fared: `absent` means nothing of the kind is connected. */
export type SourceState = 'ok' | 'absent' | 'error';

export const assetKinds = ['hosts', 'clusters', 'nodes', 'pods', 'network', 'services'] as const;
export type AssetKind = (typeof assetKinds)[number];
export type AssetHealth = 'healthy' | 'warn' | 'bad' | 'unknown_majority' | 'unknown' | 'idle' | 'partial' | 'empty' | 'absent' | 'error';

export interface Issue {
  name: string;
  status: 'bad' | 'warn' | 'unknown';
}

/** The health of one class of assets. With a state other than `ok` the counts mean nothing. */
export interface Asset {
  kind: AssetKind;
  state: SourceState;
  health?: AssetHealth;
  total: number;
  ok: number;
  warn: number;
  bad: number;
  unknown: number;
  idle: number;
  /** How many of the idle ones have no recent samples: their traffic is unknown, not absent. */
  traffic_unknown?: number;
  /** Some cluster could not be read: the counts cover the readable ones only. */
  partial: boolean;
  /** The cluster this row opens; 0 when there is none. */
  focus: number;
  issues: Issue[] | null;
  /** Set by the page, not the server: this read failed and the row is the last good one. */
  stale?: boolean;
  lastSuccessAt?: number;
}

/** Splits the idle count into those known to be idle and those whose traffic is unknown. */
export function idleSplit(asset: Pick<Asset, 'idle' | 'traffic_unknown'>): { idle: number; trafficUnknown: number } {
  const trafficUnknown = Math.max(0, Math.min(asset.traffic_unknown ?? 0, asset.idle));
  return { idle: asset.idle - trafficUnknown, trafficUnknown };
}

export type FindingStatus = 'queued' | 'investigating' | 'awaiting_review' | 'confirmed' | 'rejected' | 'inconclusive' | 'failed' | 'skipped';

export interface ActiveIncident extends Incident {
  /** no_fault is set instead of root_cause when the report found the alert reflects no fault. */
  finding: { status: FindingStatus; root_cause: string; no_fault?: string } | null;
}

export interface HomeAlert extends Incident {
  activity?: AlertCycle;
  related_fault?: RelatedFault;
}

export interface HomeIncidents {
  state: 'ok' | 'error';
  total: number;
  by_severity: Partial<Record<Severity, number>>;
  firing_alerts: number;
  items: ActiveIncident[] | null;
  active_alerts: ActiveAlert[] | null;
  active_alert_total: number;
  unmerged_alerts?: HomeAlert[] | null;
  findings_state: 'ok' | 'error';
  /** Set by the page, not the server: this read failed and this is the last good answer. */
  stale?: boolean;
  lastSuccessAt?: number;
}

/** `terminal` (a terminal window on one machine) comes only from a host's own feed, not the home page's. */
export type ChangeKind = 'action' | 'workflow' | 'config' | 'terminal' | 'edge';

export interface Change {
  kind: ChangeKind;
  /** For a terminal window, when it opened; `status` is then "active" or "ended". */
  at: string;
  action: string;
  status: string;
  subject: string;
  actor: string;
  actor_name: string;
  id: number;
  parent_id: number;
  postmortem_id?: number;
  /** An Edge's grants that changed ("edge.scope" only): actions, terminal, containers. */
  changed?: string[] | null;
}

export interface HomeChanges {
  items: Change[] | null;
  sources: { name: ChangeKind; state: 'ok' | 'error' }[] | null;
}

export const todoKinds = ['approval', 'unclaimed', 'mine', 'terminal', 'rejected', 'expired', 'inspection'] as const;
export type TodoKind = (typeof todoKinds)[number];

export interface TodoItem extends IncidentTitle {
  kind: TodoKind;
  id: number;
  at: string;
  action: string;
  device: string;
  severity: Severity | '';
  risk: 'low' | 'medium' | 'high' | '';
  who: string;
  until: string | null;
  note: string;
  count: number;
}

export type TodoSourceName = 'approvals' | 'incidents' | 'terminal' | 'requests' | 'inspections';

export const actionableOrder: TodoSourceName[] = ['approvals', 'incidents', 'terminal', 'inspections'];

/** Use source totals even when the server only returns a preview of the items. */
export function todoBreakdown(sources: HomeTodo['sources']) {
  return actionableOrder.flatMap(name => {
    const source = sources?.find(entry => entry.name === name);
    return source?.state === 'ok' && source.total > 0 ? [source] : [];
  });
}

export interface HomeTodo {
  items: TodoItem[] | null;
  sources: { name: TodoSourceName; state: 'ok' | 'error'; total: number }[] | null;
  actionable_total: number;
  notification_total: number;
  /** The approvals count can outlive a partial response without altering the current to-do list. */
  previousApprovals?: { total: number; at: number };
}

// Every block polls on its own and keeps what it shows while the next answer is on its way, so a
// refresh never drops back to the skeleton. TanStack pauses the timers while the tab is hidden.
const poll = { placeholderData: keepPreviousData, retry: 1 } as const;

// A source that fails once after answering keeps its last good answer on screen, marked `stale`,
// rather than flashing to "couldn't load" and back. The server reports that failure inside a 200
// (state "error"), which TanStack's own keep-previous cannot see, so the query function merges it
// with what the cache holds. Only a block that has never loaded shows its failure state.

const assetsKey = ['home', 'assets'];
const incidentsKey = ['home', 'incidents'];
const todoKey = ['home', 'todo'];

export interface HomeAssets {
  items: Asset[];
  now: string;
}

export function useHomeAssets() {
  const client = useQueryClient();
  return useQuery({
    queryKey: assetsKey,
    queryFn: async () => {
      const next = await api<HomeAssets>('/home/assets');
      const previous = client.getQueryState<HomeAssets>(assetsKey);
      return {
        ...next,
        items: next.items.map(asset => {
          const last = previous?.data?.items.find(item => item.kind === asset.kind);
          return asset.state === 'error' && last?.state === 'ok'
            ? { ...last, stale: true, lastSuccessAt: last.lastSuccessAt ?? previous?.dataUpdatedAt }
            : asset;
        }),
      };
    },
    refetchInterval: 15_000,
    ...poll,
  });
}

export function useHomeIncidents(enabled = true) {
  const client = useQueryClient();
  return useQuery({
    queryKey: incidentsKey,
    enabled,
    queryFn: async (): Promise<HomeIncidents> => {
      const next = await api<HomeIncidents>('/home/incidents');
      if (next.state === 'ok') return { ...next, lastSuccessAt: Date.now() };
      const previous = client.getQueryState<HomeIncidents>(incidentsKey);
      return previous?.data?.state === 'ok'
        ? { ...previous.data, stale: true, lastSuccessAt: previous.data.lastSuccessAt ?? previous.dataUpdatedAt }
        : next;
    },
    refetchInterval: 15_000,
    ...poll,
  });
}

export interface ChangeDailyPoint {
  date: string;
  action: number;
  workflow: number;
  config: number;
  failed: number;
}

export interface ChangesSummary {
  days: number;
  timezone: string;
  total: number;
  daily: ChangeDailyPoint[];
}

export function useHomeChanges() {
  return useQuery({ queryKey: ['home', 'changes'], queryFn: () => api<HomeChanges>('/home/changes'), refetchInterval: 15_000, ...poll });
}

export function useHomeChangesSummary(days = 7, tz?: string, enabled = true) {
  const validTz = tz && tz !== 'Local' ? tz : '';
  const params = new URLSearchParams({ days: String(days) });
  if (validTz) params.set('tz', validTz);
  return useQuery({
    queryKey: ['home', 'changes', 'summary', days, validTz],
    queryFn: () => api<ChangesSummary>(`/home/changes/summary?${params}`),
    enabled,
    staleTime: 60_000,
    refetchInterval: 60_000,
    retry: (count, err) => !(err instanceof ApiError && err.status === 404) && count < 1,
  });
}

export function useHomeTodo(enabled: boolean) {
  const client = useQueryClient();
  return useQuery({
    queryKey: todoKey,
    queryFn: async (): Promise<HomeTodo> => {
      const next = await api<HomeTodo>('/home/todo');
      if (!next.sources?.some(s => s.name === 'approvals' && s.state === 'error')) return next;
      const previous = client.getQueryState<HomeTodo>(todoKey);
      if (previous?.error instanceof ApiError && (previous.error.status === 401 || previous.error.status === 403)) return next;
      const last = previous?.data?.sources?.find(s => s.name === 'approvals' && s.state === 'ok');
      const previousApprovals = last && previous ? { total: last.total, at: previous.dataUpdatedAt } : previous?.data?.previousApprovals;
      return { ...next, previousApprovals };
    },
    refetchInterval: 15_000, enabled, ...poll,
  });
}
