import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';
import { catalogKeys, tryCatalog } from '../../lib/catalog';

/**
 * Where alerts go once Alertmanager has grouped them: the notification policies (a tree, like
 * Alertmanager's routes), the inhibition rules and the time windows. All three are site catalogs;
 * Picus generates alertmanager.yml from them, writes it for the bundled Alertmanager and offers it
 * as a file for an external one.
 */
export const policyDir = 'notification-policies';
export const inhibitDir = 'inhibit-rules';
export const intervalDir = 'time-intervals';
export const rootPolicy = 'default';

export type MatchOp = '=' | '!=' | '=~' | '!~';
export interface Matcher {
  label: string;
  op: MatchOp;
  value: string;
}

export interface PolicyEntry {
  name: string;
  parent?: string;
  order?: number;
  matchers?: Matcher[];
  /** Channel names; `*` is every enabled channel. Missing inherits the parent; empty means Picus sends nothing. */
  channels?: string[];
  /** The Alertmanager receiver this node hands alerts to as well (one Picus has no channel for). Written by imports. */
  passthrough?: string;
  continue?: boolean;
  group_by?: string[];
  group_wait?: string;
  group_interval?: string;
  repeat_interval?: string;
  active_time_intervals?: string[];
  mute_time_intervals?: string[];
  samples?: unknown[];
}

export interface InhibitEntry {
  name: string;
  source: Matcher[];
  target: Matcher[];
  equal?: string[];
  enabled: boolean;
  samples?: unknown[];
}

export interface TimeRange {
  start_time: string;
  end_time: string;
}

/** One rule of a time window, as Alertmanager writes it: every list that is set must match. */
export interface TimeRule {
  times?: TimeRange[];
  weekdays?: string[];
  days_of_month?: string[];
  months?: string[];
  years?: string[];
  location?: string;
}

export interface IntervalEntry {
  name: string;
  location?: string;
  times: TimeRule[];
  samples?: unknown[];
}

export interface ChannelName {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
}

/** Only a complete lookup can establish that a referenced channel is missing. */
export type ChannelList = { items: ChannelName[]; complete: boolean } | 'pending' | 'error';

/** Channel names for the policy forms: operators pick them without seeing the channels' settings. */
export function useChannelNames() {
  return useQuery({
    queryKey: ['notify', 'channel-names'],
    queryFn: () => api<{ items: ChannelName[] | null; truncated?: boolean }>('/notify/channel-names')
      .then(r => ({ items: r.items ?? [], complete: r.truncated === false })),
    staleTime: 30_000,
  });
}

// ---- Try ----

export interface PolicyHit {
  name: string;
  path: string[];
  channels: string[];
  passthrough: string;
  repeat_interval: string;
  group_by: string[] | null;
  muted: boolean;
  muted_by: string;
  outside_active: boolean;
}

export interface PolicyTryResult {
  hits: PolicyHit[];
  inhibited_by: { rule: string; source: Matcher[]; equal: string[] | null }[];
}

export function tryPolicies(entry: PolicyEntry, input: { labels: Record<string, string>; at?: string }) {
  return tryCatalog<PolicyTryResult>(policyDir, { key: entry.name, value: entry, input });
}

export interface InhibitTryResult {
  rules: { name: string; enabled: boolean; inhibited: boolean; source_matches: boolean; target_matches: boolean; equal_mismatch: string[] }[];
}

export function tryInhibit(entry: InhibitEntry, input: { source: Record<string, string>; target: Record<string, string> }) {
  return tryCatalog<InhibitTryResult>(inhibitDir, { key: entry.name, value: entry, input });
}

export interface IntervalTryResult {
  intervals: { name: string; active: boolean; upcoming: { start: string; end: string }[] }[];
}

export function tryIntervals(entry: IntervalEntry, input: { at?: string; days?: number }) {
  return tryCatalog<IntervalTryResult>(intervalDir, { key: entry.name, value: entry, input });
}

// ---- Alertmanager configuration ----

export type AmMode = 'bundled' | 'external' | 'none';
export type DriftState = 'in_sync' | 'drifted' | 'unreadable' | 'not_configured' | 'generate_failed';

export interface AmStatus {
  mode: AmMode;
  /** False when the bundled Alertmanager runs a hand-edited file Picus has not taken over: importing it hands it over. */
  managed: boolean;
  public_url_set: boolean;
  last_publish: { at: string; ok: boolean; code: string; message: string } | null;
  drift: { state: DriftState; differences: string[] | null; message: string };
  /** Whether what Alertmanager runs is what the policies generate, secrets included (bundled only; external is never confirmed here). */
  runtime: { state: RuntimeState; reason?: RuntimeReason };
}

export type RuntimeState = 'in_sync' | 'drifted' | 'unconfirmed';
export type RuntimeReason = 'not_configured' | 'external' | 'unreachable' | 'unreadable' | 'generate_failed' | 'hash_unreadable' | 'secrets_differ' | 'unmanaged';

export function useAmStatus() {
  return useQuery({ queryKey: ['alertmanager-config'], queryFn: () => api<AmStatus>('/alertmanager-config'), refetchInterval: 60_000, retry: false });
}

export interface ReportItem {
  kind: string;
  name: string;
  action: 'converted' | 'passthrough' | 'kept' | 'dropped';
  reason: string;
}

export interface ImportPreview {
  digest: string;
  source: ImportSource['source'];
  preview: {
    policies: PolicyEntry[];
    channels: { name: string; kind: string; url: string; has_secret: boolean; missing_secret: boolean }[];
    inhibits: InhibitEntry[];
    intervals: IntervalEntry[];
    report: ReportItem[];
    warnings: string[] | null;
  };
  removes: { dir: string; key: string }[] | null;
  keeps: { dir: string; key: string }[] | null;
}

export type ImportSource = { source: 'text'; yaml: string } | { source: 'alertmanager' };

export function previewImport(input: ImportSource) {
  return api<ImportPreview>('/alertmanager-config/import/preview', { method: 'POST', body: input });
}

export interface ImportRecord {
  id: number;
  kind: 'import' | 'rollback';
  status: 'applying' | 'applied' | 'failed';
  source: string;
  created_at: string;
  created_by: string;
  report: ReportItem[] | null;
  channels: number;
  entries: number;
  rolled_back_at: string | null;
  can_rollback: boolean;
  /** What undoing it left behind: an operation still `applying` with this waits for an admin; a `failed` one with it was accepted as is. */
  revert_issue: RevertIssue | null;
}

export interface EntryRef { dir: string; key: string }
/** `modified`: edited after the import (secret filled in, enabled, renamed); `workflow`: a workflow sends to it. */
export interface ChannelConflict { id: number; name: string; reason: 'modified' | 'workflow' }

export interface RevertIssue {
  conflicts: EntryRef[];
  failed: EntryRef[];
  kept_channels: ChannelConflict[];
  at: string;
}

export function useImports(enabled = true) {
  return useQuery({
    queryKey: ['alertmanager-config', 'imports'],
    queryFn: () => api<{ items: ImportRecord[] | null }>('/alertmanager-config/imports').then(r => r.items ?? []),
    enabled,
  });
}

/** After an import or a rollback, everything it touched: the three catalogs, the channels, the status. */
function useInvalidateAll() {
  const client = useQueryClient();
  return () => {
    for (const dir of [policyDir, inhibitDir, intervalDir]) void client.invalidateQueries({ queryKey: ['catalog', dir] });
    void client.invalidateQueries({ queryKey: catalogKeys.domains });
    void client.invalidateQueries({ queryKey: ['notify'] });
    void client.invalidateQueries({ queryKey: ['alertmanager-config'] });
  };
}

export function useConfirmImport(onDone?: (id: number) => void) {
  const invalidate = useInvalidateAll();
  return useMutation({
    mutationFn: (body: ImportSource & { digest: string; note?: string }) => api<{ id: number }>('/alertmanager-config/import', { method: 'POST', body }),
    onSuccess: r => { invalidate(); onDone?.(r.id); },
  });
}

export function useRollbackImport(onDone?: () => void) {
  const invalidate = useInvalidateAll();
  return useMutation({
    mutationFn: (id: number) => api<{ id: number }>(`/alertmanager-config/imports/${id}/rollback`, { method: 'POST' }),
    onSuccess: () => { invalidate(); onDone?.(); },
  });
}

/** Retries undoing a stuck import or rollback; with `accept`, leaves what could not be undone as it is and closes it. */
export function useResolveImport(onDone?: () => void) {
  const invalidate = useInvalidateAll();
  return useMutation({
    mutationFn: ({ id, accept }: { id: number; accept: boolean }) =>
      api<{ status: string }>(`/alertmanager-config/imports/${id}/resolve`, { method: 'POST', body: { accept } }),
    onSuccess: () => { invalidate(); onDone?.(); },
    onError: () => invalidate(),
  });
}

export const configFileURL = '/api/v1/alertmanager-config/file';

// ---- DSL AI Draft & 7-Day Historical Replay Simulation ----

export type PolicyKind = 'policy' | 'inhibit' | 'silence' | 'interval';

export interface SyntheticAlert {
  alertname: string;
  severity: string;
  service?: string;
  instance?: string;
  labels?: Record<string, string>;
  fired_at?: string;
  ends_at?: string;
}

export interface SimulatePolicyRequest {
  kind: PolicyKind;
  candidate: Record<string, unknown>;
  lookback_days?: number;
  synthetic_alerts?: SyntheticAlert[];
}

type ReplayChannelStatus = 'unknown' | 'none' | 'partial' | 'enabled' | 'conclusions_only';

export interface PolicySimSample {
  fired_at?: string;
  ends_at?: string;
  unknown?: boolean;
  alertname: string;
  severity: string;
  service: string;
  labels: Record<string, string>;
  before_action: string;
  after_action: string;
  before_channel_status?: ReplayChannelStatus;
  after_channel_status?: ReplayChannelStatus;
  matched_rule?: string;
  inhibited_by?: string;
  silenced_by?: string;
  changed: boolean;
}

export interface SimulatePolicyResponse {
  valid: boolean;
  issues: string[];
  lookback_days: number;
  // Older replays did not record the historical window or sampling limits.
  coverage?: {
    window_start: string;
    window_end: string;
    history_available?: boolean;
    real_alert_total: number;
    targets_truncated: boolean;
    sources_truncated: boolean;
    complete: boolean;
  };
  interval_scope?: {
    mode: 'global_assumption' | 'referenced';
    referenced_policies: string[];
  };
  channel_scope?: {
    status: 'unknown' | 'empty' | 'disabled' | 'enabled' | 'conclusions_only';
    enabled_count?: number;
    delivery_verified: false;
  };
  total_replayed: number;
  real_alert_count: number;
  synthetic_count: number;
  rerouted_count: number;
  newly_silenced_count: number;
  newly_inhibited_count: number;
  p1_affected_count: number;
  unknown_count?: number;
  risk_level: 'low' | 'medium' | 'high';
  risk_warnings: string[];
  samples: PolicySimSample[];
}

export interface SilenceMatcherSpec {
  name?: string;
  label?: string;
  op?: MatchOp | string;
  value: string;
  is_regex?: boolean;
  is_equal?: boolean;
  isRegex?: boolean;
  isEqual?: boolean;
}

export interface DraftPolicyRequest {
  prompt: string;
  kind?: 'auto' | PolicyKind;
  lookback_days?: number;
  language?: string;
}

export interface DraftPolicyResponse {
  kind: PolicyKind;
  explanation: string;
  candidate: Record<string, unknown>;
  simulation: SimulatePolicyResponse | null;
  issues: string[];
}

export function simulatePolicy(body: SimulatePolicyRequest) {
  return api<SimulatePolicyResponse>('/dsl/alert-policy/simulate', { method: 'POST', body });
}

export function draftPolicy(body: DraftPolicyRequest) {
  return api<DraftPolicyResponse>('/dsl/alert-policy/ai-draft', { method: 'POST', body });
}

export function useSimulatePolicy() {
  return useMutation({ mutationFn: simulatePolicy });
}

export function useDraftPolicy() {
  return useMutation({ mutationFn: draftPolicy });
}
