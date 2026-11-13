import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Incident, Severity } from '../incidents/api';

/** How one source or asset class fared: `absent` means nothing of the kind is connected. */
export type SourceState = 'ok' | 'absent' | 'error';

export const assetKinds = ['hosts', 'clusters', 'nodes', 'pods', 'network', 'services'] as const;
export type AssetKind = (typeof assetKinds)[number];

export interface Issue {
  name: string;
  status: 'bad' | 'warn' | 'unknown';
}

/** The health of one class of assets. With a state other than `ok` the counts mean nothing. */
export interface Asset {
  kind: AssetKind;
  state: SourceState;
  total: number;
  ok: number;
  warn: number;
  bad: number;
  unknown: number;
  idle: number;
  /** Some cluster could not be read: the counts cover the readable ones only. */
  partial: boolean;
  /** The cluster this row opens; 0 when there is none. */
  focus: number;
  issues: Issue[] | null;
}

export type FindingStatus = 'queued' | 'investigating' | 'pending' | 'confirmed' | 'rejected' | 'inconclusive' | 'failed' | 'skipped';

export interface ActiveIncident extends Incident {
  finding: { status: FindingStatus; root_cause: string } | null;
}

export interface HomeIncidents {
  state: 'ok' | 'error';
  total: number;
  by_severity: Partial<Record<Severity, number>>;
  firing_alerts: number;
  items: ActiveIncident[] | null;
  findings_state: 'ok' | 'error';
}

export type ChangeKind = 'action' | 'workflow' | 'config';

export interface Change {
  kind: ChangeKind;
  at: string;
  action: string;
  status: string;
  subject: string;
  actor: string;
  actor_name: string;
  id: number;
  parent_id: number;
}

export interface HomeChanges {
  items: Change[] | null;
  sources: { name: ChangeKind; state: 'ok' | 'error' }[] | null;
}

export const todoKinds = ['approval', 'unclaimed', 'mine', 'terminal', 'rejected', 'expired', 'inspection'] as const;
export type TodoKind = (typeof todoKinds)[number];

export interface TodoItem {
  kind: TodoKind;
  id: number;
  at: string;
  title: string;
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

export interface HomeTodo {
  items: TodoItem[] | null;
  sources: { name: TodoSourceName; state: 'ok' | 'error'; total: number }[] | null;
}

// Every block polls on its own and keeps what it shows while the next answer is on its way, so a
// refresh never drops back to the skeleton. TanStack pauses the timers while the tab is hidden.
const poll = { placeholderData: keepPreviousData, retry: 1 } as const;

export function useHomeAssets() {
  return useQuery({ queryKey: ['home', 'assets'], queryFn: () => api<{ items: Asset[]; now: string }>('/home/assets'), refetchInterval: 20_000, ...poll });
}

export function useHomeIncidents() {
  return useQuery({ queryKey: ['home', 'incidents'], queryFn: () => api<HomeIncidents>('/home/incidents'), refetchInterval: 15_000, ...poll });
}

export function useHomeChanges() {
  return useQuery({ queryKey: ['home', 'changes'], queryFn: () => api<HomeChanges>('/home/changes'), refetchInterval: 15_000, ...poll });
}

export function useHomeTodo(enabled: boolean) {
  return useQuery({ queryKey: ['home', 'todo'], queryFn: () => api<HomeTodo>('/home/todo'), refetchInterval: 15_000, enabled, ...poll });
}
