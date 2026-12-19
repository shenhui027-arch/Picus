import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import type { BatchResult, Layer } from '../../lib/catalog';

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
  /** What is in effect without the console's change (the server file's setting or the built-in one). */
  default_enabled: boolean;
  default_level: Level;
  default_levels: RuleLevels | null;
  /** Where the setting in effect comes from; the console's layer wins over a server file. */
  catalog_source: Layer;
  /** Every layer that has the check; "ui" means the console changed it and "restore" can drop that. */
  catalog_layers: Layer[];
  /** The console's own change (a patch), null when there is none. */
  ui_value: CheckLayer | null;
  /** The check's latest version in the history; 0 when it has none. */
  version: number;
  /** The level can be picked here (not set by a ladder or by code). */
  level_editable: boolean;
  /** Reporting thresholds the Edge applies, as in effect; default is the value without the console's change. */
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
  /** Allowed values, [min, max]. */
  range: [number, number] | null;
  /** The reported attribute this threshold gates (the one the ladder levels), if any. */
  attr: string;
}

/** The console's layer of a check as the catalog writes it: only what differs from below. */
export interface CheckLayer extends Record<string, unknown> {
  id: string;
  enabled?: boolean;
  level?: Level;
  params?: Record<string, number>;
  levels?: { steps: RuleLevelStep[]; otherwise?: Level | '' };
}

export const checksDir = 'host-checks';

export interface RuleLevelStep {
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
  task_name: string;
  trigger: RunTrigger;
  triggered_by: string;
  status: RunStatus;
  created_at: string;
  started_at: string | null;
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
  created_at: string;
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

/** The console changed this check; "restore" drops that. */
export const ruleChanged = (item: RuleItem) => !item.covered_by && item.catalog_layers.includes('ui');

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

type BatchItem = { key: string; value: CheckLayer } | { key: string; restore: true };

function normalLevels(levels: { steps: RuleLevelStep[]; otherwise?: string } | null | undefined) {
  if (!levels) return null;
  return { steps: levels.steps.map(s => ({ min: s.min, max: s.max, level: s.level })), otherwise: levels.otherwise ?? '' };
}

/** The console layer of `rule` with `change` applied; fields equal to what is below are dropped. Null: nothing left, restore. */
export function checkLayer(rule: RuleItem, change: Partial<Omit<CheckLayer, 'id'>>): CheckLayer | null {
  const layer: CheckLayer = { ...(rule.ui_value ?? {}), ...change, id: rule.id };
  if (layer.enabled === undefined || layer.enabled === rule.default_enabled) delete layer.enabled;
  if (layer.level === undefined || layer.level === rule.default_level) delete layer.level;
  if (layer.params) {
    const params = Object.fromEntries(Object.entries(layer.params).filter(([name, value]) => rule.params.find(p => p.name === name)?.default !== value));
    if (Object.keys(params).length) layer.params = params;
    else delete layer.params;
  }
  if (layer.levels && JSON.stringify(normalLevels(layer.levels)) === JSON.stringify(normalLevels(rule.default_levels))) delete layer.levels;
  return Object.keys(layer).length > 1 ? layer : null;
}

/** A save of one check from the tuning form: the catalog's own entry endpoint, so the history shows it as one version. */
export function checkBatchItem(rule: RuleItem, layer: CheckLayer | null): BatchItem | null {
  if (layer) return { key: rule.id, value: layer };
  return rule.catalog_layers.includes('ui') ? { key: rule.id, restore: true } : null;
}

async function sendBatch(rules: RuleItem[], layers: (CheckLayer | null)[], note?: string) {
  const items: BatchItem[] = [];
  const base_versions: Record<string, number> = {};
  rules.forEach((rule, i) => {
    const item = checkBatchItem(rule, layers[i]);
    if (!item) return;
    items.push(item);
    base_versions[rule.id] = rule.version;
  });
  if (items.length === 0) return;
  await api<BatchResult>(`/catalog/${checksDir}/batch`, { method: 'POST', body: { items, note, base_versions } });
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
    onSettled: () => {
      void client.invalidateQueries({ queryKey: rootKey });
      void client.invalidateQueries({ queryKey: ['catalog', checksDir] });
    },
  });
}

/** Switches checks on or off: one batch in the catalog, one version per check. */
export function useSetRules() {
  const client = useQueryClient();
  return useRulesMutation(
    (input: { ids: string[]; enabled: boolean }) => {
      const rules = (client.getQueryData<RulesResponse>(rulesKey)?.items ?? []).filter(item => input.ids.includes(item.id));
      return sendBatch(rules, rules.map(rule => checkLayer(rule, { enabled: input.enabled })));
    },
    ({ enabled }) => () => enabled,
  );
}

/** Drops the console's change of `ids`: each goes back to the server file's setting or the default. */
export function useResetRules() {
  const client = useQueryClient();
  return useRulesMutation(
    (input: { ids: string[] }) => {
      const rules = (client.getQueryData<RulesResponse>(rulesKey)?.items ?? []).filter(item => input.ids.includes(item.id));
      return sendBatch(rules, rules.map(() => null));
    },
    () => item => item.default_enabled,
  );
}

/** Invalidates what a check save changes. */
export function useRulesRefresh() {
  const client = useQueryClient();
  return () => {
    void client.invalidateQueries({ queryKey: rootKey });
    void client.invalidateQueries({ queryKey: ['catalog', checksDir] });
  };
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

export interface HostSecDailyPoint {
  date: string;
  new_count: number;
  closed_count: number;
  open_snapshot: number;
}

export interface HostSecCategorySeverity extends LevelCounts {
  category: Category;
}

export interface HostCategoryMatrixCell {
  device_id: number;
  device_name: string;
  category: Category;
  open_count: number;
  max_level: Level | '';
}

export interface HostSecCompliance {
  score: number | null;
  scanned_hosts: number;
  total_hosts: number;
  critical_open: number;
  high_open: number;
  medium_open: number;
  low_open: number;
  accepted_count: number;
  ignored_count: number;
}

export interface HostSecStats {
  days: number;
  daily: HostSecDailyPoint[];
  by_category: HostSecCategorySeverity[];
  host_category_matrix?: HostCategoryMatrixCell[];
  compliance?: HostSecCompliance;
}

export function useHostSecStats(days: 14 | 30 = 14) {
  return useQuery({
    queryKey: ['host-security', 'stats', days],
    queryFn: () => api<HostSecStats>(`/host-security/stats?days=${days}`),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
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
