import { describe, expect, it } from 'vitest';
import type { CandidateStep, DenoiseResult, Finding, Plan } from './api';
import {
  buildReplayUrl,
  configEditGroups,
  configFieldsToText,
  configTextToFields,
  formatParamsText,
  groupStepsByPhase,
  isStepEvidenceUnused,
  normalizePlan,
  parseEventIdList,
  parseParamsText,
  partitionFindings,
  publishBlockReason,
  referencedEventIds,
  resolveThreeWayHighlight,
  sortPackageFiles,
} from './model';

const sampleEvidence: DenoiseResult = {
  steps: [
    {
      index: 1,
      kind: 'check',
      class: 'observe',
      evidence: 'version',
      command: 'nginx -v',
      exit_code: 0,
      ref: { event_id: 101, window_id: 1, session_id: 10, device_id: 5, seq: 1, started_at: '2026-11-26T00:00:05Z', offset_ms: 5000 },
      repeats: [
        { event_id: 102, window_id: 1, session_id: 10, device_id: 5, seq: 2, started_at: '2026-11-26T00:00:08Z', offset_ms: 8000 },
      ],
      reasons: ['evidence'],
      needs_review: false,
    },
    {
      index: 2,
      kind: 'write',
      class: 'write',
      mapping: 'reload',
      action: 'service.reload',
      command: 'systemctl reload nginx.service',
      exit_code: 0,
      ref: { event_id: 103, window_id: 1, session_id: 10, device_id: 5, seq: 3, started_at: '2026-11-26T00:00:15Z', offset_ms: 15000 },
      reasons: ['precheck'],
      needs_review: false,
    },
    {
      index: 3,
      kind: 'manual',
      class: 'unknown',
      command: 'custom-script',
      exit_code: null,
      ref: { event_id: 104, window_id: 1, session_id: 11, device_id: 5, seq: 1, started_at: '2026-11-26T00:00:20Z', offset_ms: 2000 },
      reasons: ['unknown'],
      needs_review: true,
    },
  ],
  folded: [
    {
      ref: { event_id: 105, window_id: 1, session_id: 10, device_id: 5, seq: 4, started_at: '2026-11-26T00:00:25Z', offset_ms: 25000 },
      command: 'ls -la',
      reason: 'browse',
    },
  ],
  side: [
    {
      ref: { event_id: 106, window_id: 1, session_id: 10, device_id: 5, seq: 5, started_at: '2026-11-26T00:00:30Z', offset_ms: 30000 },
      command: 'systemctl reload nginx.service',
      exit_code: 1,
      reason: 'failed-attempt',
      retried_by: 2,
    },
  ],
  gaps: [
    {
      ref: { event_id: 107, window_id: 1, session_id: 11, device_id: 5, seq: 2, started_at: '2026-11-26T00:00:40Z', offset_ms: 22000 },
      gap: 'disconnected',
    },
  ],
};

const samplePlan: Plan = {
  name: 'nginx-config-reload',
  title: 'NGINX reload',
  description: 'Reload configuration safely',
  component: 'nginx',
  kind: 'config_change',
  summary: 'Check then reload',
  risks: [],
  manual: [],
  roles: [{ name: 'canary', min_nodes: 1, order: 1 }],
  params: [{ name: 'unit', kind: 'unit', values: ['nginx.service'], required: true }],
  version_pairs: [{ from: '1.26.2', to: '1.26.3' }],
  steps: [
    { id: 's3', phase: 'verify', role: 'canary', title: 'Verify service', probes: ['nginx.unit_active'], evidence: [101], executable: true },
    { id: 's1', phase: 'version_check', role: 'canary', title: 'Check version', probes: ['nginx.binary'], evidence: [101], executable: true },
    { id: 's2', phase: 'change', role: 'canary', title: 'Reload service', action: 'service.reload', params: { unit: '{{unit}}' }, evidence: [103], depends_on: ['s1'], executable: true },
  ],
  rollback: [{ for_step: 's2', action: 'config.restore' }],
  open_questions: [],
};

describe('evidence three-way linkage and unused detection', () => {
  it('links an evidence event to plan steps and replay offset, including folded repeats', () => {
    const byPrimary = resolveThreeWayHighlight({ kind: 'event', eventId: 101 }, samplePlan, sampleEvidence);
    expect([...byPrimary.eventIds]).toEqual([101]);
    expect([...byPrimary.stepIds]).toEqual(['s3', 's1']);
    expect(byPrimary.replayRef?.offset_ms).toBe(5000);

    const byRepeat = resolveThreeWayHighlight({ kind: 'event', eventId: 102 }, samplePlan, sampleEvidence);
    expect([...byRepeat.stepIds]).toEqual(['s3', 's1']);
    expect(byRepeat.replayRef?.offset_ms).toBe(8000);
  });

  it('links a plan step back to its evidence events and replay offset', () => {
    const hl = resolveThreeWayHighlight({ kind: 'step', stepId: 's2' }, samplePlan, sampleEvidence);
    expect([...hl.stepIds]).toEqual(['s2']);
    expect([...hl.eventIds]).toEqual([103]);
    expect(hl.replayRef?.session_id).toBe(10);
    expect(hl.replayRef?.offset_ms).toBe(15000);
  });

  it('identifies candidate steps unused by the plan', () => {
    const refs = referencedEventIds(samplePlan);
    expect(isStepEvidenceUnused(sampleEvidence.steps[0], refs)).toBe(false);
    expect(isStepEvidenceUnused(sampleEvidence.steps[1], refs)).toBe(false);
    expect(isStepEvidenceUnused(sampleEvidence.steps[2], refs)).toBe(true);

    const unusedStep: CandidateStep = {
      ...sampleEvidence.steps[0],
      ref: { ...sampleEvidence.steps[0].ref, event_id: 999 },
      repeats: [{ ...sampleEvidence.steps[0].ref, event_id: 102 }],
    };
    expect(isStepEvidenceUnused(unusedStep, refs)).toBe(true);
  });
});

describe('plan phases, findings, publish permissions, and package files', () => {
  it('groups steps into canonical four-phase order', () => {
    const grouped = groupStepsByPhase(samplePlan.steps);
    expect(grouped.map(g => g.phase)).toEqual(['version_check', 'change', 'verify']);
    expect(grouped[0].steps.map(s => s.id)).toEqual(['s1']);
    expect(grouped[1].steps.map(s => s.id)).toEqual(['s2']);
    expect(grouped[2].steps.map(s => s.id)).toEqual(['s3']);
  });

  it('partitions findings into errors, warnings, and unregistered steps', () => {
    const findings: Finding[] = [
      { rule: 'gap', level: 'warning', message: 'has gap' },
      { rule: 'action-unregistered', level: 'error', step: 's2', field: 'action', message: 'unregistered' },
    ];
    const res = partitionFindings(findings);
    expect(res.errors).toHaveLength(1);
    expect(res.warnings).toHaveLength(1);
    expect(res.unregisteredSteps.has('s2')).toBe(true);
    expect(res.byStep.get('s2')).toHaveLength(1);
  });

  it('computes publish block reason for self-publish vs non-admin vs allowed', () => {
    expect(publishBlockReason({ status: 'draft', can_publish: true, can_edit: false }, 'admin')).toBeNull();
    expect(publishBlockReason({ status: 'draft', can_publish: false, can_edit: true }, 'admin')).toBe('selfPublish');
    expect(publishBlockReason({ status: 'draft', can_publish: false, can_edit: true }, 'operator')).toBe('selfPublish');
    expect(publishBlockReason({ status: 'draft', can_publish: false, can_edit: false }, 'operator')).toBe('adminOnly');
    expect(publishBlockReason({ status: 'published', can_publish: false, can_edit: false }, 'operator')).toBeNull();
  });

  it('builds replay URLs with clamped offset_ms and optional change id', () => {
    expect(buildReplayUrl({ session_id: 42, offset_ms: -10 })).toBe('/terminal/sessions/42?offset_ms=0');
    expect(buildReplayUrl({ session_id: 42, offset_ms: 12345.6 }, 9)).toBe('/terminal/sessions/42?offset_ms=12346&change=9');
  });

  it('orders package files with canonical files first', () => {
    const sorted = sortPackageFiles({
      'references/config.diff': 'diff',
      'references/provenance.json': '{}',
      'params.yaml': 'params',
      'change.yaml': 'change',
      'SKILL.md': '# skill',
    });
    expect(sorted.map(([path]) => path)).toEqual([
      'SKILL.md',
      'change.yaml',
      'params.yaml',
      'references/provenance.json',
      'references/config.diff',
    ]);
  });

  it('round-trips params text and parses event IDs', () => {
    const text = formatParamsText({ unit: '{{unit}}', timeout: '30' });
    expect(parseParamsText(text)).toEqual({ unit: '{{unit}}', timeout: '30' });
    expect(parseParamsText('  \n invalid_line \n')).toBeUndefined();
    expect(parseEventIdList('101, 102 0 -1 abc 103')).toEqual([101, 102, 103]);
  });
});

describe('config edit fields', () => {
  it('round-trips key=value lines through the API JSON', () => {
    const json = configTextToFields('worker_processes=2\n\n worker_rlimit_nofile = 1024 \nnot a field');
    expect(JSON.parse(json)).toEqual({ worker_processes: '2', worker_rlimit_nofile: '1024' });
    expect(configFieldsToText(json)).toBe('worker_processes=2\nworker_rlimit_nofile=1024');
    expect(configFieldsToText('not json')).toBe('');
  });

  it('keeps config_edits when normalizing a plan', () => {
    const edits = { s5: { file: 'nginx.conf', format: 'nginx' as const, fields: '{"worker_processes":"2"}' } };
    expect(normalizePlan({ config_edits: edits } as never).config_edits).toEqual(edits);
  });
});

describe('config edit review groups (#562)', () => {
  const apply = (id: string, role: string, evidence: number[], title = '修改登记的配置') => ({
    id, role, phase: 'change' as const, title, action: 'config.apply', params: { root: '{{config_root}}' }, evidence, executable: false,
  });
  const twoEditsTwoRoles = [
    apply('s3', 'canary', [101]), apply('s4', 'canary', [102]),
    apply('s9', 'follower', [101], '（与 s3 重复）修改登记的配置'), apply('s10', 'follower', [102]),
  ];

  it('groups only the role copies of the same recorded edit', () => {
    expect(configEditGroups({ steps: twoEditsTwoRoles }).map(g => g.ids)).toEqual([['s3', 's9'], ['s4', 's10']]);
  });

  it('reviews a step without evidence on its own', () => {
    const steps = [apply('s3', 'canary', []), apply('s9', 'follower', [])];
    expect(configEditGroups({ steps }).map(g => g.ids)).toEqual([['s3'], ['s9']]);
  });

  it('keeps copies apart when their stored edits differ', () => {
    const a = { file: 'nginx.conf', format: 'nginx' as const, fields: '{"worker_processes":"2"}' };
    const b = { ...a, fields: '{"worker_processes":"4"}' };
    const groups = configEditGroups({ steps: twoEditsTwoRoles, config_edits: { s3: a, s9: b, s4: a, s10: a } });
    expect(groups.map(g => g.ids)).toEqual([['s3'], ['s4', 's10'], ['s9']]);
  });
});
