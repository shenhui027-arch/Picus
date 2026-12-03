import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import type { PlanKind, PlanParam, PlanRole, VersionPair } from './api';

export type RunStatus =
  | 'prechecking'
  | 'precheck_failed'
  | 'ready'
  | 'running'
  | 'paused'
  | 'unknown'
  | 'failed'
  | 'succeeded'
  | 'cancelled'
  | 'expired'
  | 'rolling_back'
  | 'rolled_back'
  | 'rollback_failed'
  | 'manual';

export type StepStatus =
  | 'waiting'
  | 'awaiting_approval'
  | 'approved'
  | 'dispatched'
  | 'succeeded'
  | 'failed'
  | 'unknown'
  | 'refused'
  | 'skipped'
  | 'cancelled'
  | 'expired'
  | 'superseded';

export type StepPhase = 'precheck' | 'version_check' | 'change' | 'verify' | 'observe';
export type StepDirection = 'forward' | 'rollback';
export type ApprovalKind = 'per_step' | 'groupable' | 'none';
export type ApprovalClass = 'root' | 'restart' | 'config' | 'package';
export type RunMode = 'stepwise' | 'group';
export type ResolutionOutcome = 'succeeded' | 'failed' | 'not_run';
export type LedgerStatus = 'succeeded' | 'failed' | 'refused' | 'in_progress' | 'unknown' | 'not_seen';

export interface HostReason {
  reason: string;
  seq?: number;
  detail?: string;
}

export interface DeviceOption {
  id: number;
  name: string;
  online: boolean;
  bindable: boolean;
  reasons?: HostReason[];
}

export interface Eligibility {
  successes: number;
  threshold: number;
  eligible: boolean;
  last_reset?: string;
}

export interface RunOptions {
  revision_id: number;
  skill_name: string;
  revision: number;
  content_digest: string;
  component: string;
  kind: PlanKind | string;
  requires_version_pair: boolean;
  version_pairs: VersionPair[];
  roles: PlanRole[];
  params: PlanParam[];
  devices: DeviceOption[];
  eligibility: Record<string, Eligibility>;
}

export interface StartRunRequest {
  digest: string;
  from_version: string;
  to_version: string;
  bindings: Record<string, number[]>;
  params: Record<string, string>;
  environment: string;
  note: string;
}

export interface BoundDevice {
  id: number;
  name: string;
  scope_digest: string;
  config_roots?: Record<string, string>;
}

export interface RoleBinding {
  role: string;
  order: number;
  devices: BoundDevice[];
}

export interface PlannedStep {
  seq: number;
  plan_step: string;
  role: string;
  device_id: number;
  device: string;
  phase: StepPhase;
  title: string;
  action?: string;
  params?: Record<string, string>;
  approval: ApprovalKind;
  classes?: ApprovalClass[];
  depends_on?: number[];
}

export interface PlannedRollback {
  for_seq: number;
  action?: string;
  params?: Record<string, string>;
  manual?: string;
}

export interface RunPlan {
  skill_name: string;
  revision: number;
  content_digest: string;
  component: string;
  kind: string;
  from_version: string;
  to_version: string;
  roles: RoleBinding[];
  observe_seconds: number;
  steps: PlannedStep[];
  rollback: PlannedRollback[];
}

export interface BackupFile {
  path: string;
  sha256: string;
  mode: number;
  uid: number;
  gid: number;
  size: number;
}

export interface BackupReceipt {
  id: string;
  root: string;
  files: BackupFile[];
  bytes: number;
  created_at: string;
  expires_at: string;
}

export interface PackageReceipt {
  manager: string;
  file: string;
  sha256: string;
  name: string;
  version: string;
  scriptlets?: string[];
  transaction?: string[];
}

export interface ChangeState {
  at: string;
  installed_version?: string;
  config?: Record<string, string>;
  unit_active?: string;
}

export interface ChangeActionResult {
  exit_code: number;
  output: string;
  truncated: boolean;
  timed_out: boolean;
  duration_ms: number;
  reason?: string;
}

export interface ChangeReceipt {
  op_id: string;
  status: LedgerStatus;
  reason?: string;
  replayed: boolean;
  already_at?: boolean;
  result: ChangeActionResult;
  started_at?: string | null;
  finished_at?: string | null;
  before?: ChangeState | null;
  after?: ChangeState | null;
  backup?: BackupReceipt | null;
  package?: PackageReceipt | null;
}

export interface ChangeActionFinding {
  key: string;
  ok: boolean;
  reason?: string;
  installed_version?: string;
  artifact?: PackageReceipt | null;
  config?: Record<string, string>;
  unit_active?: string;
  already_at?: boolean;
}

export interface ChangeProbeResult {
  key: string;
  ok: boolean;
  version?: string;
  output?: string;
  reason?: string;
  /** A verify probe that also failed before the change: not available on this host, not a regression. */
  unavailable?: boolean;
}

export interface ChangePrecheckResult {
  at: string;
  actions: ChangeActionFinding[];
  probes: ChangeProbeResult[];
  terminal_open: boolean;
  package_manager?: string;
  backup_free_mb: number;
}

export interface HostPrecheck {
  device_id: number;
  device: string;
  at: string;
  ok: boolean;
  reasons?: HostReason[];
  result?: ChangePrecheckResult | null;
  skill_ops?: ChangeProbeResult[];
  /** The verify probes of the host's role as they answered before the change. */
  verify_baseline?: ChangeProbeResult[];
}

export interface StepRecord {
  id: number;
  run_id: number;
  seq: number;
  direction: StepDirection;
  attempt: number;
  plan_step: string;
  role: string;
  device_id: number;
  device_name: string;
  phase: StepPhase;
  action?: string;
  params?: Record<string, string>;
  approval: ApprovalKind;
  request_id?: number | null;
  op_id?: string;
  status: StepStatus;
  reason?: string;
  pre?: unknown;
  post?: unknown;
  receipt?: ChangeReceipt | null;
  backup?: BackupReceipt | null;
  already_at: boolean;
  resolved_by?: string;
  resolution?: ResolutionOutcome | string;
  created_at: string;
  dispatched_at?: string | null;
  finished_at?: string | null;
}

export interface ChangeRun {
  id: number;
  revision_id: number;
  skill_name: string;
  revision: number;
  content_digest: string;
  component: string;
  from_version: string;
  to_version: string;
  environment: string;
  params: Record<string, string>;
  mode: RunMode;
  status: RunStatus;
  reason?: string;
  requested_by: string;
  note?: string;
  expires_at: string;
  rollback_expires_at?: string;
  created_at: string;
  updated_at: string;
  finished_at?: string | null;
  plan: RunPlan;
  plan_digest: string;
  precheck?: HostPrecheck[];
  precheck_at?: string | null;
  steps?: StepRecord[];
  group_request_id?: number | null;
  eligibility: Eligibility;
  can_start: boolean;
  can_cancel: boolean;
  can_rollback: boolean;
  rollback_unavailable_reason?: string;
  can_request_group: boolean;
}

export interface ChangeRunSummary {
  id: number;
  revision_id: number;
  skill_name: string;
  revision: number;
  component: string;
  from_version: string;
  to_version: string;
  hosts: number;
  mode: RunMode;
  status: RunStatus;
  reason?: string;
  requested_by: string;
  created_at: string;
  finished_at?: string | null;
  waiting: number;
}

const runsListKey = ['change-runs', 'list'] as const;
const runDetailKey = (id: number) => ['change-runs', 'one', id] as const;

const fastPollRunStatuses = new Set<RunStatus>(['prechecking', 'running', 'rolling_back']);
const terminalRunStatuses = new Set<RunStatus>(['succeeded', 'cancelled', 'expired', 'rolled_back']);

export function useRunOptions(revisionId: number, enabled = true) {
  return useQuery({
    queryKey: ['change-skills', 'run-options', revisionId],
    queryFn: () => api<RunOptions>(`/change-skills/${revisionId}/run-options`),
    enabled: enabled && Number.isInteger(revisionId) && revisionId > 0,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404 || error.status === 409)) && count < 2,
  });
}

export function useStartChangeRun(revisionId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: StartRunRequest) =>
      api<ChangeRun>(`/change-skills/${revisionId}/runs`, { method: 'POST', body }),
    onSuccess: created => {
      client.setQueryData(runDetailKey(created.id), created);
      void client.invalidateQueries({ queryKey: runsListKey });
    },
  });
}

export function useChangeRuns(params?: { status?: RunStatus | ''; revisionId?: number }, enabled = true) {
  const status = params?.status ?? '';
  const revisionId = params?.revisionId ?? 0;
  const sp = new URLSearchParams();
  if (status) sp.set('status', status);
  if (revisionId > 0) sp.set('revision_id', String(revisionId));
  const query = sp.toString();
  return useQuery({
    queryKey: [...runsListKey, status, revisionId],
    queryFn: () => api<{ items: ChangeRunSummary[] }>(`/change-runs${query ? `?${query}` : ''}`),
    enabled,
    placeholderData: keepPreviousData,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
    refetchInterval: q => {
      const items = q.state.data?.items;
      if (!items) return false;
      return items.some(item => fastPollRunStatuses.has(item.status) || item.waiting > 0) ? 3000 : 15_000;
    },
  });
}

export function useChangeRun(id: number, enabled = true) {
  return useQuery({
    queryKey: runDetailKey(id),
    queryFn: () => api<ChangeRun>(`/change-runs/${id}`),
    enabled: enabled && Number.isInteger(id) && id > 0,
    retry: (count, error) => !(error instanceof ApiError && (error.status === 403 || error.status === 404)) && count < 2,
    refetchInterval: q => {
      if (q.state.error instanceof ApiError && q.state.error.status === 404) return false;
      const run = q.state.data;
      if (!run) return false;
      if (fastPollRunStatuses.has(run.status)) return 2000;
      return terminalRunStatuses.has(run.status) && !run.can_rollback ? false : 10_000;
    },
  });
}

function useRunMutation<Input>(fn: (input: Input) => Promise<ChangeRun>) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: updated => {
      client.setQueryData(runDetailKey(updated.id), updated);
      void client.invalidateQueries({ queryKey: runsListKey });
      void client.invalidateQueries({ queryKey: ['actions', 'approvals'] });
    },
  });
}

export const useRefreshPrecheck = (id: number) =>
  useRunMutation(() => api<ChangeRun>(`/change-runs/${id}/precheck`, { method: 'POST', body: {} }));

export const useResumeChangeRun = (id: number) =>
  useRunMutation(() => api<ChangeRun>(`/change-runs/${id}/resume`, { method: 'POST', body: {} }));

export const useRequestGroupApproval = (id: number) =>
  useRunMutation(() => api<ChangeRun>(`/change-runs/${id}/group-approval`, { method: 'POST', body: {} }));

export const useCancelChangeRun = (id: number) =>
  useRunMutation((note: string) => api<ChangeRun>(`/change-runs/${id}/cancel`, { method: 'POST', body: note ? { note } : {} }));

export const useRollbackChangeRun = (id: number) =>
  useRunMutation((note: string) => api<ChangeRun>(`/change-runs/${id}/rollback`, { method: 'POST', body: note ? { note } : {} }));

export const useRetryRunStep = (runId: number) =>
  useRunMutation((stepId: number) => api<ChangeRun>(`/change-runs/${runId}/steps/${stepId}/retry`, { method: 'POST', body: {} }));

export const useResolveRunStep = (runId: number) =>
  useRunMutation((input: { stepId: number; outcome: ResolutionOutcome | ''; note: string }) =>
    api<ChangeRun>(`/change-runs/${runId}/steps/${input.stepId}/resolve`, {
      method: 'POST',
      body: { outcome: input.outcome, note: input.note },
    }),
  );

export function useStepOpStatus(runId: number) {
  return useMutation({
    mutationFn: (stepId: number) => api<ChangeReceipt>(`/change-runs/${runId}/steps/${stepId}/op`),
  });
}
