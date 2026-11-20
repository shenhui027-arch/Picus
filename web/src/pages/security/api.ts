import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Category = 'security' | 'fault' | 'anomaly' | 'malware';
export type Level = 'critical' | 'high' | 'medium' | 'low';
export type RuleKind = 'detect' | 'inventory';
export type RuleSource = 'file' | 'proc' | 'log' | 'command' | 'network' | 'facts' | 'alert';
export type FindingStatus = 'open' | 'accepted' | 'ignored' | 'fixed';
export type Change = 'found' | 'new' | 'changed';
export type CheckState = 'ok' | 'degraded' | 'not_applicable' | 'failed' | 'unsupported' | 'pending' | 'disabled';
export type DeviceScanStatus = 'ok' | 'offline' | 'edge_outdated' | 'failed' | 'pending';
export type RunStatus = 'queued' | 'running' | 'done' | 'failed';
export type RunTrigger = 'schedule' | 'manual';
type FindingActionKind = 'accept' | 'ignore' | 'reopen' | 'recheck';

export const categories: Category[] = ['security', 'fault', 'anomaly', 'malware'];
export const validLevels: Level[] = ['critical', 'high', 'medium', 'low'];

export interface LevelCounts {
  critical: number;
  high: number;
  medium: number;
  low: number;
}

interface StatusCounts {
  open: number;
  accepted: number;
  ignored: number;
  fixed: number;
}

export interface RuleItem {
  id: string;
  category: Category;
  kind: RuleKind;
  level: Level;
  source: RuleSource;
  cost_ms: number;
  requires: string[];
  covered_by: string;
  enabled: boolean;
  default_enabled: boolean;
  /** Turned off by a site catalog file; the console cannot turn it on. */
  site_disabled: boolean;
  /** Reporting thresholds the Edge applies, as in effect; default is the built-in value. */
  params: RuleParam[];
  /** Level ladder over one attribute, null for a rule judged by its level or by code. */
  levels: RuleLevels | null;
  open_count: number;
  device_count: number;
  not_applicable_count: number;
  avg_duration_ms: number;
}

export interface RuleParam {
  name: string;
  value: number;
  default: number;
}

interface RuleLevelStep {
  min?: number;
  max?: number;
  level: Level;
}

export interface RuleLevels {
  attr: string;
  steps: RuleLevelStep[];
  otherwise: Level | '';
}

interface RulesResponse {
  enabled: boolean;
  items: RuleItem[];
}

export interface SkippedRuleSummary {
  rule_id: string;
  devices: number;
}

export interface Run {
  id: number;
  task_id: number | null;
  task_name: string;
  trigger: RunTrigger;
  triggered_by: string;
  status: RunStatus;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  duration_ms: number;
  device_total: number;
  device_done: number;
  rule_total: number;
  new_count: number;
  open_count: number;
  failed_devices: number;
  skipped: SkippedRuleSummary[] | null;
}

export interface RunDeviceSkipped {
  rule_id: string;
  reason: string;
}

export interface RunDevice {
  device_id: number;
  device_name: string;
  status: DeviceScanStatus;
  detail: string;
  duration_ms: number;
  new_count: number;
  skipped: RunDeviceSkipped[] | null;
}

export interface RunDetail extends Run {
  devices: RunDevice[];
}

export interface Task {
  id: number;
  name: string;
  enabled: boolean;
  interval_minutes: number;
  device_ids: number[];
  rule_ids: string[];
  next_run_at: string | null;
  created_by: string;
  created_at: string;
  updated_at: string;
  last_run: Run | null;
}

export interface TaskInput {
  name: string;
  enabled: boolean;
  interval_minutes: number;
  device_ids: number[];
  rule_ids: string[];
}

export interface Finding {
  id: number;
  device_id: number;
  device_name: string;
  rule_id: string;
  category: Category;
  item_key: string;
  change: Change;
  level: Level;
  status: FindingStatus;
  summary: string;
  first_seen_at: string;
  last_seen_at: string;
  closed_at: string | null;
  closed_by: string;
  note: string;
  incident_id: number | null;
}

export interface BaselineEntry {
  id: number;
  rule_id?: string;
  item_key?: string;
  fingerprint: string;
  summary: string;
  source: 'auto' | 'accepted' | 'ignored';
  accepted_by: string;
  note: string;
  created_at: string;
}

export interface FindingDetail extends Finding {
  fingerprint: string;
  evidence: string[] | null;
  attrs: Record<string, string> | null;
  baseline: BaselineEntry | null;
  topology_node_id: number | null;
}

export interface OverviewDevice {
  device_id: number;
  device_name: string;
  status: DeviceScanStatus;
  detail: string;
  scanned_at: string | null;
  open: LevelCounts;
}

interface Overview {
  enabled: boolean;
  open: LevelCounts;
  rules: {
    total: number;
    enabled: number;
    covered: number;
  };
  devices: OverviewDevice[];
}

export interface DeviceRule {
  id: string;
  category: Category;
  kind: RuleKind;
  enabled: boolean;
  covered_by: string;
  state: CheckState;
  detail: string;
  source: RuleSource | (string & {});
  item_count: number;
  truncated: boolean;
  baseline_ready: boolean;
  baseline_count: number;
  duration_ms: number;
  scanned_at: string | null;
}

interface DeviceCoverage {
  device_id: number;
  device_name: string;
  status: DeviceScanStatus;
  detail: string;
  root: string;
  scanned_at: string | null;
  attempted_at: string | null;
  scanning: boolean;
  rules: DeviceRule[];
}

interface FindingFilter {
  deviceId?: number;
  status: FindingStatus | 'all';
  category?: Category;
  level?: Level;
  rule?: string;
  q?: string;
  limit: number;
  offset: number;
}

interface FindingsResponse {
  total: number;
  items: Finding[];
  counts: StatusCounts;
}

export const isRunActive = (run: Pick<Run, 'status'> | null | undefined): boolean =>
  Boolean(run && (run.status === 'queued' || run.status === 'running'));

const rootKey = ['host-security'] as const;
const rulesKey = ['host-security', 'rules'] as const;
const tasksKey = ['host-security', 'tasks'] as const;
const overviewKey = ['host-security', 'overview'] as const;

function findingParams(filter: FindingFilter): URLSearchParams {
  const params = new URLSearchParams({ status: filter.status, limit: String(filter.limit) });
  if (filter.deviceId !== undefined) params.set('device_id', String(filter.deviceId));
  if (filter.category) params.set('category', filter.category);
  if (filter.level) params.set('level', filter.level);
  if (filter.rule) params.set('rule', filter.rule);
  if (filter.q) params.set('q', filter.q);
  if (filter.offset > 0) params.set('offset', String(filter.offset));
  return params;
}

export function useRules() {
  return useQuery({
    queryKey: rulesKey,
    queryFn: () => api<RulesResponse>('/host-security/rules'),
  });
}

/** A rule the console can switch whose switch is not where the catalog puts it. */
export const ruleChanged = (item: RuleItem) => !item.covered_by && !item.site_disabled && item.enabled !== item.default_enabled;

/** Shows `ids` switched by `next` at once, the overview count with them; the context rolls it back. */
async function patchRules(client: QueryClient, ids: string[], next: (item: RuleItem) => boolean) {
  await Promise.all([
    client.cancelQueries({ queryKey: rulesKey }),
    client.cancelQueries({ queryKey: overviewKey }),
  ]);
  const beforeRules = client.getQueryData<RulesResponse>(rulesKey);
  const beforeOverview = client.getQueryData<Overview>(overviewKey);
  const idSet = new Set(ids);

  if (beforeRules) {
    const nextItems = beforeRules.items.map(item =>
      idSet.has(item.id) && !item.covered_by ? { ...item, enabled: next(item) } : item,
    );
    client.setQueryData<RulesResponse>(rulesKey, { ...beforeRules, items: nextItems });
    if (beforeOverview) {
      const nextEnabled = nextItems.filter(item => !item.covered_by && item.enabled).length;
      client.setQueryData<Overview>(overviewKey, {
        ...beforeOverview,
        rules: { ...beforeOverview.rules, enabled: nextEnabled },
      });
    }
  }
  return { beforeRules, beforeOverview };
}

function useRulesMutation<T extends { ids: string[] }>(
  send: (input: T) => Promise<void>,
  next: (input: T) => (item: RuleItem) => boolean,
) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: send,
    onMutate: (input: T) => patchRules(client, input.ids, next(input)),
    onError: (_err, _vars, context) => {
      if (context?.beforeRules) client.setQueryData(rulesKey, context.beforeRules);
      if (context?.beforeOverview) client.setQueryData(overviewKey, context.beforeOverview);
    },
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useSetRules() {
  return useRulesMutation(
    (input: { ids: string[]; enabled: boolean }) => api<void>('/host-security/rules', { method: 'PUT', body: input }),
    ({ enabled }) => item => (enabled && item.site_disabled ? item.enabled : enabled),
  );
}

/** Drops the console's switch of `ids`: each goes back to the catalog's default. */
export function useResetRules() {
  return useRulesMutation(
    (input: { ids: string[] }) => api<void>('/host-security/rules/reset', { method: 'POST', body: input }),
    () => item => !item.site_disabled && item.default_enabled,
  );
}

export function useTasks() {
  return useQuery({
    queryKey: tasksKey,
    queryFn: () => api<{ items: Task[] }>('/host-security/tasks'),
    refetchInterval: query => (query.state.data?.items.some(task => isRunActive(task.last_run)) ? 3000 : 30_000),
  });
}

export function useSaveTask() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id?: number; input: TaskInput }) =>
      id
        ? api<Task>(`/host-security/tasks/${id}`, { method: 'PUT', body: input })
        : api<Task>('/host-security/tasks', { method: 'POST', body: input }),
    onMutate: async ({ id, input }) => {
      if (!id) return undefined;
      await client.cancelQueries({ queryKey: tasksKey });
      const before = client.getQueryData<{ items: Task[] }>(tasksKey);
      if (before) {
        client.setQueryData<{ items: Task[] }>(tasksKey, {
          ...before,
          items: before.items.map(item => (item.id === id ? { ...item, ...input } : item)),
        });
      }
      return { before };
    },
    onError: (_err, _vars, context) => {
      if (context?.before) client.setQueryData(tasksKey, context.before);
    },
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useDeleteTask() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/host-security/tasks/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useRunTask() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<{ run_id: number }>(`/host-security/tasks/${id}/run`, { method: 'POST', body: {} }),
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useRuns(limit = 20, taskId?: number) {
  const params = new URLSearchParams({ limit: String(limit) });
  if (taskId !== undefined) params.set('task_id', String(taskId));
  return useQuery({
    queryKey: ['host-security', 'runs', limit, taskId ?? null],
    queryFn: () => api<{ items: Run[] }>(`/host-security/runs?${params}`),
    placeholderData: keepPreviousData,
    refetchInterval: query => (query.state.data?.items.some(isRunActive) ? 3000 : false),
  });
}

export function useRun(id: number | null) {
  return useQuery({
    queryKey: ['host-security', 'run', id],
    queryFn: () => api<RunDetail>(`/host-security/runs/${id}`),
    enabled: id !== null,
    refetchInterval: query => (isRunActive(query.state.data) ? 3000 : false),
  });
}

export function useScan() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { device_ids?: number[]; rule_ids?: string[] } = {}) =>
      api<{ run_id: number }>('/host-security/scans', {
        method: 'POST',
        body: { device_ids: input.device_ids ?? [], rule_ids: input.rule_ids ?? [] },
      }),
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useOverview() {
  return useQuery({
    queryKey: overviewKey,
    queryFn: () => api<Overview>('/host-security/overview'),
    refetchInterval: 60_000,
  });
}

export function useFindings(filter: FindingFilter) {
  const params = findingParams(filter);
  return useQuery({
    queryKey: ['host-security', 'findings', params.toString()],
    queryFn: () => api<FindingsResponse>(`/host-security/findings?${params}`),
    placeholderData: keepPreviousData,
  });
}

export function useFinding(id: number | null, poll = false) {
  return useQuery({
    queryKey: ['host-security', 'finding', id],
    queryFn: () => api<FindingDetail>(`/host-security/findings/${id}`),
    enabled: id !== null,
    refetchInterval: poll ? 3000 : false,
  });
}

type FindingActionInput<K extends FindingActionKind> = { id: number } & (
  K extends 'accept' | 'ignore' ? { note?: string } : unknown
);
type FindingActionOutput<K extends FindingActionKind> = K extends 'recheck'
  ? { run_id: number }
  : FindingDetail;

export function useFindingAction<K extends FindingActionKind>(kind: K) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: FindingActionInput<K>) => {
      const body = kind === 'accept' || kind === 'ignore'
        ? { note: (input as { note?: string }).note ?? '' }
        : {};
      return api<FindingActionOutput<K>>(`/host-security/findings/${input.id}/${kind}`, {
        method: 'POST',
        body,
      });
    },
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}

export function useDeviceCoverage(id: number | null) {
  return useQuery({
    queryKey: ['host-security', 'device', id],
    queryFn: () => api<DeviceCoverage>(`/host-security/devices/${id}`),
    enabled: id !== null,
    refetchInterval: query => (query.state.data?.scanning ? 3000 : false),
  });
}

export function useBaseline(deviceId: number, ruleId: string | null) {
  return useQuery({
    queryKey: ['host-security', 'baseline', deviceId, ruleId],
    queryFn: () =>
      api<{ items: BaselineEntry[] }>(`/host-security/devices/${deviceId}/baseline?rule=${encodeURIComponent(ruleId!)}`),
    enabled: deviceId > 0 && ruleId !== null,
  });
}

export function useDeleteBaseline() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/host-security/baseline/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: rootKey }),
  });
}
