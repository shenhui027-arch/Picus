import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type RestartForm = 'systemd' | 'container' | 'process' | 'pod';

/** One time an object went down and came back (or was given up on). A time nobody knows is null. */
export interface RestartRecord {
  id: number;
  object_key: string;
  form: RestartForm;
  device_id: number | null;
  cluster_id: number | null;
  name: string;
  node_id: number | null;
  attrs: { image?: string; runtime?: string; ports?: number[]; namespace?: string; pod?: string; container?: string; workload_kind?: string; workload_name?: string; host?: string };
  down_at: string | null;
  up_at: string | null;
  downtime_ms: number | null;
  exit_code: number | null;
  signal: string;
  /** exit-code, signal, core-dump, oom-kill, watchdog, timeout, start-limit-hit, success, stopped, unknown */
  reason: string;
  trigger: 'auto' | 'manual' | 'unknown';
  restarts: number | null;
  missed: number;
  gave_up: boolean;
  source: 'passive' | 'hook' | 'backfill' | 'kube';
  precision: 'exact' | 'down_upper_bound' | 'count_only';
  abnormal: boolean;
  incident_id: number | null;
  incident_kind: '' | 'single' | 'loop';
  created_at: string;
}

export interface CoverageGap {
  host: string;
  host_name: string;
  form: RestartForm;
  reason: string;
  detail?: string;
  from?: string;
  to?: string;
}

export interface FormCoverage {
  host: string;
  host_name: string;
  form: RestartForm;
  state: Coverage['state'];
  first_observed_at: string | null;
  through: string | null;
  intervals: { from: string; to: string }[];
}

/** Even an observed window can have records in flight after the last catch-up time. */
export interface Coverage {
  state: 'observed' | 'partial' | 'unobservable' | 'unknown';
  missing: CoverageGap[] | null;
  forms: FormCoverage[];
  through?: string;
}

interface RestartList {
  items: RestartRecord[] | null;
  total: number;
  from: string;
  to: string;
  coverage: Coverage;
}

interface ObjectSummary {
  object_key: string;
  form: RestartForm;
  name: string;
  device_id: number | null;
  cluster_id: number | null;
  node_id: number | null;
  count: number;
  abnormal: number;
  last: RestartRecord;
}

interface RestartSummary {
  from: string;
  to: string;
  total: number;
  abnormal: number;
  objects: ObjectSummary[] | null;
}

/** What the restarts of a page are: a host's objects, a topology node's, a cluster's pods. */
export interface RestartScope {
  deviceIds?: number[];
  nodeIds?: number[];
  clusterIds?: number[];
}

/** The window the detail pages show. */
export const restartDays = 7;
const poll = { refetchInterval: 30_000, staleTime: 15_000 } as const;

function scopeParams(scope: RestartScope): URLSearchParams {
  const params = new URLSearchParams({ hours: String(restartDays * 24) });
  for (const id of scope.deviceIds ?? []) params.append('device_id', String(id));
  for (const id of scope.nodeIds ?? []) params.append('node_id', String(id));
  for (const id of scope.clusterIds ?? []) params.append('cluster_id', String(id));
  return params;
}

const isEmpty = (scope: RestartScope) => !scope.deviceIds?.length && !scope.nodeIds?.length && !scope.clusterIds?.length;

export function useRestarts(scope: RestartScope) {
  const params = scopeParams(scope);
  return useQuery({
    queryKey: ['restarts', 'list', params.toString()],
    queryFn: () => api<RestartList>(`/restarts?${params}`),
    enabled: !isEmpty(scope),
    ...poll,
  });
}

/** The records of each object, newest first, by object key. */
export function byObject(items: RestartRecord[] | null | undefined): Map<string, RestartRecord[]> {
  const out = new Map<string, RestartRecord[]>();
  for (const item of items ?? []) out.set(item.object_key, [...(out.get(item.object_key) ?? []), item]);
  return out;
}

/** Whether one form of a host can be watched for restarts, as the Edge last said. */
export interface RestartObserver {
  host: string;
  form: RestartForm;
  observable: boolean;
  /** Why not, when not observable: an observer reason code. */
  reason: string;
  detail: string;
  /** How it is watched: "journal" or "properties" for systemd; empty for other forms. */
  mode?: string;
  hooks: boolean;
}

/** How a device's services, containers and processes are watched for restarts. */
export function useRestartObservers(deviceId: number) {
  return useQuery({
    queryKey: ['restarts', 'observers', deviceId],
    queryFn: () => api<{ items: RestartObserver[] | null }>(`/restarts/observers?device_id=${deviceId}`),
    ...poll,
  });
}

/** How often each object restarted in the last `hours`; the topology marks and the home page read it. */
export function useRestartSummary(hours = 24) {
  return useQuery({ queryKey: ['restarts', 'summary', hours], queryFn: () => api<RestartSummary>(`/restarts/summary?hours=${hours}`), ...poll });
}
