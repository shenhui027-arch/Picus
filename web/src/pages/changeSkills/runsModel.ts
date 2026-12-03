import type { PlanParam, PlanRole } from './api';
import type {
  ChangeRun,
  ChangeState,
  DeviceOption,
  Eligibility,
  LedgerStatus,
  PlannedStep,
  RunOptions,
  ResolutionOutcome,
  RunStatus,
  StepPhase,
  StepRecord,
} from './runsApi';

export const runPhases: StepPhase[] = ['precheck', 'version_check', 'change', 'verify', 'observe'];

export const activeRunStatuses = new Set<RunStatus>(['prechecking', 'running', 'rolling_back']);
export const terminalRunStatuses = new Set<RunStatus>(['succeeded', 'cancelled', 'expired', 'rolled_back']);
export const frozenRunStatuses = new Set<RunStatus>(['failed', 'unknown', 'rollback_failed', 'manual']);

/** Sorts roles in execution order, putting `canary` first when orders tie. */
export function sortRoles<T extends { name?: string; role?: string; order: number }>(roles: T[]): T[] {
  return [...roles].sort((a, b) => {
    if (a.order !== b.order) return a.order - b.order;
    const nameA = a.name ?? a.role ?? '';
    const nameB = b.name ?? b.role ?? '';
    if (nameA === 'canary' && nameB !== 'canary') return -1;
    if (nameB === 'canary' && nameA !== 'canary') return 1;
    return nameA.localeCompare(nameB);
  });
}

/**
 * Parameters a requester fills when starting a run.
 * Version fields (`from_version`/`to_version`) come from the version picker or server defaults,
 * and `config_edits` / `fields` remain frozen in the approved plan.
 */
export function editableRunParams(params: PlanParam[] | null | undefined): PlanParam[] {
  return (params ?? []).filter(param => {
    if (param.kind === 'version' && (param.name === 'from_version' || param.name === 'to_version')) {
      return false;
    }
    if (param.name === 'fields' || param.name === 'config_edits') {
      return false;
    }
    return true;
  });
}

export function initialParamValues(params: PlanParam[] | null | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const param of editableRunParams(params)) {
    if (param.default !== undefined && param.default !== '') {
      out[param.name] = param.default;
    } else if (param.required && param.values && param.values.length === 1) {
      out[param.name] = param.values[0];
    }
  }
  return out;
}

export function lookupEligibility(
  map: Record<string, Eligibility> | null | undefined,
  environment: string,
): Eligibility | null {
  if (!map) return null;
  const trimmed = environment.trim();
  if (trimmed in map) return map[trimmed];
  if ('' in map) return map[''];
  return null;
}

export interface StartFormState {
  versionIndex: number;
  bindings: Record<string, number[]>;
  params: Record<string, string>;
}

export interface StartFormErrors {
  versionPair?: boolean;
  roles: Record<string, 'min_nodes' | 'unbindable'>;
  params: Record<string, 'required' | 'invalid_enum' | 'invalid_int'>;
  hasError: boolean;
}

export function formatRunVersions(from: string, to: string): string {
  return from && to && from !== to ? `${from} → ${to}` : from || to;
}

function isCanonicalInt(raw: string): number | null {
  if (!/^-?\d+$/.test(raw)) return null;
  const parsed = Number(raw);
  if (!Number.isSafeInteger(parsed) || String(parsed) !== raw) return null;
  return parsed;
}

export function validateStartForm(options: RunOptions, state: StartFormState): StartFormErrors {
  const roles: Record<string, 'min_nodes' | 'unbindable'> = {};
  const params: Record<string, 'required' | 'invalid_enum' | 'invalid_int'> = {};

  const versionPairInvalid =
    options.requires_version_pair && !options.version_pairs[state.versionIndex];

  const byDeviceId = new Map<number, DeviceOption>(options.devices.map(d => [d.id, d]));
  const seen = new Set<number>();

  // Walk roles in plan order (canary first) so a device reused by a later role is the one flagged.
  for (const role of [...(options.roles as PlanRole[])].sort((a, b) => a.order - b.order)) {
    const ids = state.bindings[role.name] ?? [];
    const requiredMin = Math.max(1, role.min_nodes);
    if (ids.length < requiredMin) {
      roles[role.name] = 'min_nodes';
      continue;
    }
    const invalidDevice = ids.some(id => {
      if (seen.has(id)) return true;
      seen.add(id);
      const dev = byDeviceId.get(id);
      return !dev || !dev.bindable || !dev.online;
    });
    if (invalidDevice) {
      roles[role.name] = 'unbindable';
    }
  }

  for (const param of editableRunParams(options.params)) {
    const raw = (state.params[param.name] ?? '').trim();
    if (!raw) {
      if (param.required) params[param.name] = 'required';
      continue;
    }
    if (param.values && param.values.length > 0 && !param.values.includes(raw)) {
      params[param.name] = 'invalid_enum';
      continue;
    }
    if (param.kind === 'int') {
      const n = isCanonicalInt(raw);
      if (
        n === null ||
        (param.min !== undefined && n < param.min) ||
        (param.max !== undefined && n > param.max)
      ) {
        params[param.name] = 'invalid_int';
      }
    }
  }

  return {
    ...(versionPairInvalid ? { versionPair: true } : {}),
    roles,
    params,
    hasError: versionPairInvalid || Object.keys(roles).length > 0 || Object.keys(params).length > 0,
  };
}

export function hasPrecheckFailure(run: Pick<ChangeRun, 'status' | 'precheck'>): boolean {
  if (run.status === 'precheck_failed') return true;
  return (run.precheck ?? []).some(host => !host.ok);
}

export function isRunFrozen(status: RunStatus): boolean {
  return frozenRunStatuses.has(status);
}

export function hasGroupableWriteSteps(run: Pick<ChangeRun, 'plan'>): boolean {
  return (run.plan?.steps ?? []).some(step => step.approval === 'groupable');
}

export function canShowGroupApproval(
  run: Pick<ChangeRun, 'status' | 'mode' | 'can_request_group' | 'group_request_id' | 'eligibility' | 'plan'>,
): boolean {
  return Boolean(
    run.can_request_group &&
    run.eligibility?.eligible &&
    run.mode === 'stepwise' &&
    run.status === 'ready' &&
    !run.group_request_id &&
    hasGroupableWriteSteps(run),
  );
}

export function canResolveUnknownStep(
  run: Pick<ChangeRun, 'requested_by'>,
  step: Pick<StepRecord, 'status'>,
  currentUsername?: string,
): boolean {
  return step.status === 'unknown' && Boolean(currentUsername) && currentUsername !== run.requested_by;
}

/**
 * How the Edge's record settles an unknown step: a refusal settles itself the way a refused receipt
 * would; a record that names the outcome only needs a note; only an interrupted run is a person's call.
 * Null while the Edge is still running it.
 */
export function unknownSettlement(status: LedgerStatus): { by: 'refusal' } | { by: 'record'; outcome: ResolutionOutcome } | { by: 'person' } | null {
  switch (status) {
    case 'refused': return { by: 'refusal' };
    case 'succeeded': case 'failed': return { by: 'record', outcome: status };
    case 'not_seen': return { by: 'record', outcome: 'not_run' };
    case 'unknown': return { by: 'person' };
    case 'in_progress': return null;
  }
}

export interface MatrixColumn {
  key: string;
  planStep: string;
  phase: StepPhase;
  title: string;
  action?: string;
}

export interface MatrixCell {
  columnKey: string;
  planned?: PlannedStep;
  latest: StepRecord | null;
  attempts: StepRecord[];
}

export interface MatrixHostRow {
  deviceId: number;
  deviceName: string;
  role: string;
  cells: Record<string, MatrixCell>;
}

export interface MatrixRoleGroup {
  role: string;
  order: number;
  hosts: MatrixHostRow[];
  observeCell: MatrixCell | null;
}

export interface ProgressMatrix {
  phaseGroups: { phase: StepPhase; columns: MatrixColumn[] }[];
  columns: MatrixColumn[];
  roleGroups: MatrixRoleGroup[];
}

/**
 * Organizes forward planned steps and execution records into a role-grouped matrix
 * with columns grouped across the five lifecycle phases.
 */
export function buildProgressMatrix(run: ChangeRun): ProgressMatrix {
  const forwardPlanSteps = run.plan?.steps ?? [];
  const forwardRecords = (run.steps ?? []).filter(s => s.direction === 'forward');

  const recordsBySeq = new Map<number, StepRecord[]>();
  for (const rec of forwardRecords) {
    const bucket = recordsBySeq.get(rec.seq) ?? [];
    bucket.push(rec);
    recordsBySeq.set(rec.seq, bucket);
  }
  for (const bucket of recordsBySeq.values()) {
    bucket.sort((a, b) => a.attempt - b.attempt);
  }

  const columnsByPhase = new Map<StepPhase, MatrixColumn[]>(runPhases.map(phase => [phase, []]));
  const seenColumnKey = new Set<string>();

  for (const planned of forwardPlanSteps) {
    const phase = runPhases.includes(planned.phase) ? planned.phase : 'change';
    const key = phase === 'observe' ? 'observe' : `${phase}:${planned.plan_step}`;
    if (!seenColumnKey.has(key)) {
      seenColumnKey.add(key);
      columnsByPhase.get(phase)!.push({
        key,
        planStep: planned.plan_step,
        phase,
        title: planned.title,
        action: planned.action,
      });
    }
  }

  const phaseGroups = runPhases
    .map(phase => ({ phase, columns: columnsByPhase.get(phase)! }))
    .filter(group => group.columns.length > 0);
  const columns = phaseGroups.flatMap(group => group.columns);

  const sortedRoles = sortRoles(run.plan?.roles ?? []);
  const roleGroups: MatrixRoleGroup[] = sortedRoles.map(roleBinding => {
    let roleObserveCell: MatrixCell | null = null;
    const observePlan = forwardPlanSteps.find(
      s => s.phase === 'observe' && s.role === roleBinding.role,
    );
    if (observePlan) {
      const attempts = recordsBySeq.get(observePlan.seq) ?? [];
      roleObserveCell = {
        columnKey: 'observe',
        planned: observePlan,
        latest: attempts.length > 0 ? attempts[attempts.length - 1] : null,
        attempts,
      };
    }

    const hosts: MatrixHostRow[] = roleBinding.devices.map(device => {
      const cells: Record<string, MatrixCell> = {};
      for (const col of columns) {
        if (col.phase === 'observe') {
          if (roleObserveCell) cells[col.key] = roleObserveCell;
          continue;
        }
        const planned = forwardPlanSteps.find(
          s =>
            s.role === roleBinding.role &&
            s.device_id === device.id &&
            s.phase === col.phase &&
            s.plan_step === col.planStep,
        );
        if (!planned) continue;
        const attempts = recordsBySeq.get(planned.seq) ?? [];
        cells[col.key] = {
          columnKey: col.key,
          planned,
          latest: attempts.length > 0 ? attempts[attempts.length - 1] : null,
          attempts,
        };
      }
      return {
        deviceId: device.id,
        deviceName: device.name,
        role: roleBinding.role,
        cells,
      };
    });

    return {
      role: roleBinding.role,
      order: roleBinding.order,
      hosts,
      observeCell: roleObserveCell,
    };
  });

  return { phaseGroups, columns, roleGroups };
}

export interface RollbackStepGroup {
  seq: number;
  deviceId: number;
  deviceName: string;
  role: string;
  latest: StepRecord;
  attempts: StepRecord[];
}

export interface RollbackManualItem {
  forSeq: number;
  title: string;
  device: string;
  role: string;
  manual: string;
}

export interface RollbackPreviewTarget {
  seq: number;
  title: string;
  device: string;
  role: string;
  action?: string;
  manual?: string;
}

export function partitionRollback(run: ChangeRun): {
  steps: RollbackStepGroup[];
  manualItems: RollbackManualItem[];
  previewTargets: RollbackPreviewTarget[];
} {
  const rollbackRecords = (run.steps ?? []).filter(s => s.direction === 'rollback');
  const grouped = new Map<string, StepRecord[]>();
  for (const rec of rollbackRecords) {
    const key = `${rec.seq}:${rec.device_id}`;
    const bucket = grouped.get(key) ?? [];
    bucket.push(rec);
    grouped.set(key, bucket);
  }
  const steps: RollbackStepGroup[] = [...grouped.values()]
    .map(bucket => {
      bucket.sort((a, b) => a.attempt - b.attempt);
      const latest = bucket[bucket.length - 1];
      return {
        seq: latest.seq,
        deviceId: latest.device_id,
        deviceName: latest.device_name,
        role: latest.role,
        latest,
        attempts: bucket,
      };
    })
    .sort((a, b) => a.seq - b.seq);

  const planStepsBySeq = new Map<number, PlannedStep>(
    (run.plan?.steps ?? []).map(step => [step.seq, step]),
  );

  const manualItems: RollbackManualItem[] = [];
  for (const rb of run.plan?.rollback ?? []) {
    if (!rb.manual) continue;
    const forward = planStepsBySeq.get(rb.for_seq);
    manualItems.push({
      forSeq: rb.for_seq,
      title: forward?.title || `#${rb.for_seq}`,
      device: forward?.device || '—',
      role: forward?.role || '',
      manual: rb.manual,
    });
  }

  const forwardLatestBySeq = new Map<number, StepRecord>();
  for (const rec of run.steps ?? []) {
    if (rec.direction !== 'forward') continue;
    const prev = forwardLatestBySeq.get(rec.seq);
    if (!prev || rec.attempt > prev.attempt) {
      forwardLatestBySeq.set(rec.seq, rec);
    }
  }

  const rollbackByForSeq = new Map(
    (run.plan?.rollback ?? []).map(rb => [rb.for_seq, rb]),
  );

  const previewTargets: RollbackPreviewTarget[] = [...(run.plan?.steps ?? [])]
    .reverse()
    .flatMap(step => {
      if (!step.action || step.action === 'config.backup') return [];
      const rec = forwardLatestBySeq.get(step.seq);
      if (!rec) return [];
      const touched =
        rec.status === 'succeeded' ||
        rec.status === 'failed' ||
        rec.status === 'unknown';
      if (!touched) return [];
      const rb = rollbackByForSeq.get(step.seq);
      return [{
        seq: step.seq,
        title: step.title,
        device: step.device,
        role: step.role,
        action: rb?.action,
        manual: rb?.manual,
      }];
    });

  return { steps, manualItems, previewTargets };
}

export function observeRemainingMs(
  step: Pick<StepRecord, 'phase' | 'status' | 'dispatched_at' | 'created_at'>,
  observeSeconds: number,
  nowMs: number,
): number | null {
  if (step.phase !== 'observe' || observeSeconds <= 0) return null;
  if (step.status !== 'dispatched' && step.status !== 'approved') return null;
  const startRaw = step.dispatched_at ?? step.created_at;
  const startMs = Date.parse(startRaw);
  if (!Number.isFinite(startMs)) return null;
  return Math.max(0, startMs + observeSeconds * 1000 - nowMs);
}

export function parseConfigFields(raw?: string): { field: string; value: string }[] {
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return [];
    return Object.entries(parsed as Record<string, unknown>)
      .map(([field, val]) => ({ field, value: typeof val === 'string' ? val : String(val ?? '') }))
      .sort((a, b) => a.field.localeCompare(b.field));
  } catch {
    return [];
  }
}

export interface ConfigDigestRow {
  path: string;
  before?: string;
  after?: string;
  changed: boolean;
}

export function diffChangeStates(
  before?: ChangeState | null,
  after?: ChangeState | null,
): {
  hasState: boolean;
  versionChanged: boolean;
  unitChanged: boolean;
  configRows: ConfigDigestRow[];
} {
  if (!before && !after) {
    return { hasState: false, versionChanged: false, unitChanged: false, configRows: [] };
  }
  const versionChanged = (before?.installed_version ?? '') !== (after?.installed_version ?? '');
  const unitChanged = (before?.unit_active ?? '') !== (after?.unit_active ?? '');
  const allPaths = new Set<string>([
    ...Object.keys(before?.config ?? {}),
    ...Object.keys(after?.config ?? {}),
  ]);
  const configRows: ConfigDigestRow[] = [...allPaths]
    .sort()
    .map(path => {
      const b = before?.config?.[path];
      const a = after?.config?.[path];
      return { path, before: b, after: a, changed: b !== a };
    });
  return { hasState: true, versionChanged, unitChanged, configRows };
}
