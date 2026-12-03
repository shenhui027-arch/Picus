import { describe, expect, it } from 'vitest';
import type { ChangeRun, RunOptions } from './runsApi';
import {
  buildProgressMatrix,
  canResolveUnknownStep,
  canShowGroupApproval,
  diffChangeStates,
  editableRunParams,
  hasPrecheckFailure,
  initialParamValues,
  isRunFrozen,
  lookupEligibility,
  observeRemainingMs,
  parseConfigFields,
  partitionRollback,
  sortRoles,
  unknownSettlement,
  validateStartForm,
} from './runsModel';

const sampleOptions: RunOptions = {
  revision_id: 10,
  skill_name: 'nginx-upgrade',
  revision: 2,
  content_digest: 'sha256:abc',
  component: 'nginx',
  kind: 'upgrade',
  requires_version_pair: true,
  version_pairs: [{ from: '1.26.2', to: '1.26.3' }],
  roles: [
    { name: 'follower', min_nodes: 1, order: 2 },
    { name: 'canary', min_nodes: 1, order: 1 },
  ],
  params: [
    { name: 'from_version', kind: 'version', required: true },
    { name: 'to_version', kind: 'version', required: true },
    { name: 'unit', kind: 'unit', values: ['nginx.service'], default: 'nginx.service', required: true },
    { name: 'batch', kind: 'int', min: 1, max: 10, default: '2', required: true },
    { name: 'fields', kind: 'enum', required: false },
  ],
  devices: [
    { id: 1, name: 'qa-a', online: true, bindable: true },
    { id: 2, name: 'qa-b', online: true, bindable: true },
    { id: 3, name: 'qa-off', online: false, bindable: false, reasons: [{ reason: 'device_offline' }] },
  ],
  eligibility: {
    '': { successes: 1, threshold: 3, eligible: false },
    prod: { successes: 3, threshold: 3, eligible: true },
  },
};

function makeRun(overrides: Partial<ChangeRun> = {}): ChangeRun {
  return {
    id: 42,
    revision_id: 10,
    skill_name: 'nginx-upgrade',
    revision: 2,
    content_digest: 'sha256:abc',
    component: 'nginx',
    from_version: '1.26.2',
    to_version: '1.26.3',
    environment: 'prod',
    params: { unit: 'nginx.service' },
    mode: 'stepwise',
    status: 'ready',
    requested_by: 'alice',
    expires_at: '2026-11-28T00:00:00Z',
    created_at: '2026-11-27T00:00:00Z',
    updated_at: '2026-11-27T00:00:00Z',
    plan_digest: 'sha256:plan',
    plan: {
      skill_name: 'nginx-upgrade',
      revision: 2,
      content_digest: 'sha256:abc',
      component: 'nginx',
      kind: 'upgrade',
      from_version: '1.26.2',
      to_version: '1.26.3',
      observe_seconds: 60,
      roles: [
        { role: 'follower', order: 2, devices: [{ id: 2, name: 'qa-b', scope_digest: 's2' }] },
        { role: 'canary', order: 1, devices: [{ id: 1, name: 'qa-a', scope_digest: 's1' }] },
      ],
      steps: [
        {
          seq: 1,
          plan_step: 'check-v',
          role: 'canary',
          device_id: 1,
          device: 'qa-a',
          phase: 'version_check',
          title: 'Check version',
          approval: 'none',
        },
        {
          seq: 2,
          plan_step: 'upgrade-pkg',
          role: 'canary',
          device_id: 1,
          device: 'qa-a',
          phase: 'change',
          title: 'Upgrade package',
          action: 'package.switch_version',
          approval: 'per_step',
          classes: ['root', 'package'],
        },
        {
          seq: 3,
          plan_step: 'verify-v',
          role: 'canary',
          device_id: 1,
          device: 'qa-a',
          phase: 'verify',
          title: 'Verify service',
          approval: 'none',
        },
        {
          seq: 4,
          plan_step: 'observe',
          role: 'canary',
          device_id: 0,
          device: '',
          phase: 'observe',
          title: 'Observe canary',
          approval: 'none',
        },
        {
          seq: 5,
          plan_step: 'upgrade-pkg',
          role: 'follower',
          device_id: 2,
          device: 'qa-b',
          phase: 'change',
          title: 'Upgrade package',
          action: 'package.switch_version',
          approval: 'per_step',
          classes: ['root', 'package'],
        },
      ],
      rollback: [
        { for_seq: 2, action: 'package.switch_version' },
        { for_seq: 5, manual: 'Restore package manually' },
      ],
    },
    steps: [
      {
        id: 101,
        run_id: 42,
        seq: 2,
        direction: 'forward',
        attempt: 1,
        plan_step: 'upgrade-pkg',
        role: 'canary',
        device_id: 1,
        device_name: 'qa-a',
        phase: 'change',
        action: 'package.switch_version',
        approval: 'per_step',
        status: 'failed',
        already_at: false,
        created_at: '2026-11-27T00:01:00Z',
      },
      {
        id: 102,
        run_id: 42,
        seq: 2,
        direction: 'forward',
        attempt: 2,
        plan_step: 'upgrade-pkg',
        role: 'canary',
        device_id: 1,
        device_name: 'qa-a',
        phase: 'change',
        action: 'package.switch_version',
        approval: 'per_step',
        status: 'succeeded',
        already_at: false,
        created_at: '2026-11-27T00:02:00Z',
      },
      {
        id: 103,
        run_id: 42,
        seq: 4,
        direction: 'forward',
        attempt: 1,
        plan_step: 'observe',
        role: 'canary',
        device_id: 0,
        device_name: '',
        phase: 'observe',
        approval: 'none',
        status: 'dispatched',
        already_at: false,
        created_at: '2026-11-27T00:03:00Z',
        dispatched_at: '2026-11-27T00:03:00Z',
      },
    ],
    eligibility: { successes: 3, threshold: 3, eligible: true },
    can_start: true,
    can_cancel: true,
    can_rollback: false,
    can_request_group: true,
    ...overrides,
  };
}

describe('start form helpers', () => {
  it('sorts roles by order with canary prioritized on ties', () => {
    const sorted = sortRoles([
      { name: 'follower', order: 1 },
      { name: 'canary', order: 1 },
      { name: 'edge', order: 2 },
    ]);
    expect(sorted.map(r => r.name)).toEqual(['canary', 'follower', 'edge']);
  });

  it('filters out version pair and frozen fields params and seeds defaults', () => {
    const editable = editableRunParams(sampleOptions.params);
    expect(editable.map(p => p.name)).toEqual(['unit', 'batch']);
    expect(initialParamValues(sampleOptions.params)).toEqual({
      unit: 'nginx.service',
      batch: '2',
    });
  });

  it('looks up environment eligibility with empty-string fallback', () => {
    expect(lookupEligibility(sampleOptions.eligibility, 'prod')?.eligible).toBe(true);
    expect(lookupEligibility(sampleOptions.eligibility, 'staging')?.successes).toBe(1);
    expect(lookupEligibility(undefined, 'prod')).toBeNull();
  });

  it('validates role min_nodes, duplicate/unbindable devices, and int bounds', () => {
    const bad = validateStartForm(sampleOptions, {
      versionIndex: 0,
      bindings: { canary: [3], follower: [] },
      params: { unit: 'nginx.service', batch: '99' },
    });
    expect(bad.hasError).toBe(true);
    expect(bad.roles.canary).toBe('unbindable');
    expect(bad.roles.follower).toBe('min_nodes');
    expect(bad.params.batch).toBe('invalid_int');

    const dup = validateStartForm(sampleOptions, {
      versionIndex: 0,
      bindings: { canary: [1], follower: [1] },
      params: { unit: 'nginx.service', batch: '2' },
    });
    expect(dup.roles.follower).toBe('unbindable');

    const ok = validateStartForm(sampleOptions, {
      versionIndex: 0,
      bindings: { canary: [1], follower: [2] },
      params: { unit: 'nginx.service', batch: '5' },
    });
    expect(ok.hasError).toBe(false);
  });

  it('requires a version pair only when the run can switch versions', () => {
    const state = {
      versionIndex: 0,
      bindings: { canary: [1], follower: [2] },
      params: { unit: 'nginx.service', batch: '5' },
    };
    const noPair = { ...sampleOptions, version_pairs: [] };
    expect(validateStartForm(noPair, state).versionPair).toBe(true);
    expect(validateStartForm({ ...noPair, requires_version_pair: false }, state).hasError).toBe(false);
  });
});

describe('run detail matrix and state guards', () => {
  it('builds a phase-grouped matrix with canary first and latest attempt selected', () => {
    const matrix = buildProgressMatrix(makeRun());
    expect(matrix.phaseGroups.map(g => g.phase)).toEqual(['version_check', 'change', 'verify', 'observe']);
    expect(matrix.roleGroups.map(g => g.role)).toEqual(['canary', 'follower']);

    const canaryCell = matrix.roleGroups[0].hosts[0].cells['change:upgrade-pkg'];
    expect(canaryCell.attempts.map(a => a.attempt)).toEqual([1, 2]);
    expect(canaryCell.latest?.status).toBe('succeeded');
    expect(matrix.roleGroups[0].observeCell?.latest?.status).toBe('dispatched');
  });

  it('only shows group approval when eligible, ready, stepwise, and groupable steps exist', () => {
    // All write steps in sample are per_step, so group approval must NOT appear.
    expect(canShowGroupApproval(makeRun())).toBe(false);

    const withGroupable = makeRun({
      plan: {
        ...makeRun().plan,
        steps: [
          ...makeRun().plan.steps,
          {
            seq: 6,
            plan_step: 'cleanup',
            role: 'canary',
            device_id: 1,
            device: 'qa-a',
            phase: 'change',
            title: 'Cleanup',
            action: 'files.cleanup',
            approval: 'groupable',
          },
        ],
      },
    });
    expect(canShowGroupApproval(withGroupable)).toBe(true);
    expect(canShowGroupApproval({ ...withGroupable, eligibility: { successes: 2, threshold: 3, eligible: false } })).toBe(false);
    expect(canShowGroupApproval({ ...withGroupable, group_request_id: 88 })).toBe(false);
  });

  it('blocks unknown resolution for the requester and allows other operators', () => {
    const run = makeRun({ status: 'unknown' });
    const step = { status: 'unknown' as const };
    expect(canResolveUnknownStep(run, step, 'alice')).toBe(false);
    expect(canResolveUnknownStep(run, step, 'bob')).toBe(true);
    expect(canResolveUnknownStep(run, { status: 'failed' }, 'bob')).toBe(false);
    expect(isRunFrozen('unknown')).toBe(true);
    expect(isRunFrozen('failed')).toBe(true);
    expect(isRunFrozen('running')).toBe(false);
  });

  it('detects precheck failure, partitions rollback steps, and computes observe countdown', () => {
    expect(hasPrecheckFailure(makeRun({ status: 'precheck_failed' }))).toBe(true);
    expect(hasPrecheckFailure(makeRun({ precheck: [{ device_id: 1, device: 'qa-a', at: '', ok: false }] }))).toBe(true);
    expect(hasPrecheckFailure(makeRun({ precheck: [{ device_id: 1, device: 'qa-a', at: '', ok: true }] }))).toBe(false);

    const run = makeRun({
      steps: [
        ...makeRun().steps!,
        {
          id: 201,
          run_id: 42,
          seq: 1,
          direction: 'rollback',
          attempt: 1,
          plan_step: 'rb-1',
          role: 'canary',
          device_id: 1,
          device_name: 'qa-a',
          phase: 'change',
          action: 'package.switch_version',
          approval: 'per_step',
          status: 'awaiting_approval',
          already_at: false,
          created_at: '2026-11-27T00:05:00Z',
        },
      ],
    });
    const rb = partitionRollback(run);
    expect(rb.steps).toHaveLength(1);
    expect(rb.steps[0].latest.direction).toBe('rollback');
    expect(rb.manualItems).toHaveLength(1);
    expect(rb.previewTargets).toHaveLength(1);
    expect(rb.previewTargets[0].seq).toBe(2);

    const observeStep = makeRun().steps![2];
    const nowMs = Date.parse('2026-11-27T00:03:20Z');
    expect(observeRemainingMs(observeStep, 60, nowMs)).toBe(40_000);
  });

  it('parses config fields and diffs before/after states', () => {
    expect(parseConfigFields('{"worker_processes":"4","keepalive_timeout":"65"}')).toEqual([
      { field: 'keepalive_timeout', value: '65' },
      { field: 'worker_processes', value: '4' },
    ]);
    expect(parseConfigFields('invalid')).toEqual([]);

    const diff = diffChangeStates(
      { at: '', installed_version: '1.26.2', config: { '/etc/nginx/nginx.conf': 'aaa' } },
      { at: '', installed_version: '1.26.3', config: { '/etc/nginx/nginx.conf': 'bbb' } },
    );
    expect(diff.hasState).toBe(true);
    expect(diff.versionChanged).toBe(true);
    expect(diff.configRows).toEqual([
      { path: '/etc/nginx/nginx.conf', before: 'aaa', after: 'bbb', changed: true },
    ]);
  });
});

describe('unknownSettlement', () => {
  it('settles a refusal recorded by the Edge without asking a person', () => {
    expect(unknownSettlement('refused')).toEqual({ by: 'refusal' });
    expect(unknownSettlement('not_seen')).toEqual({ by: 'record', outcome: 'not_run' });
    expect(unknownSettlement('succeeded')).toEqual({ by: 'record', outcome: 'succeeded' });
    expect(unknownSettlement('unknown')).toEqual({ by: 'person' });
    expect(unknownSettlement('in_progress')).toBeNull();
  });
});
