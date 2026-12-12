import { describe, expect, it, vi } from 'vitest';
import type { RestartRecord } from './api';
import { markOf } from './RestartMark';
import { coverageLines } from './RestartsPanel';

// The app's i18n setup needs a page; these tests pass their own t.
vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

const record = (extra: Partial<RestartRecord>): RestartRecord => ({
  id: 1, object_key: 'container/1/a', form: 'container', device_id: 1, cluster_id: null, name: 'a', node_id: null, attrs: {},
  down_at: null, up_at: null, downtime_ms: null, exit_code: null, signal: '', reason: 'unknown', trigger: 'auto', restarts: null,
  missed: 0, gave_up: false, source: 'passive', precision: 'exact', abnormal: false, incident_id: null, incident_kind: '', created_at: '',
  ...extra,
});

// Echoes the key and its values, so a test sees which wording was picked.
const t = ((key: string | string[], values?: Record<string, unknown>) => `${Array.isArray(key) ? key.join('|') : key}${values ? JSON.stringify(values) : ''}`) as never;

describe('markOf', () => {
  it('counts the restarts a record missed, as the summary does', () => {
    const mark = markOf([record({ missed: 3, abnormal: true }), record({ id: 2 })]);
    expect(mark).toMatchObject({ count: 5, abnormal: true });
  });

  it('has no mark without records', () => {
    expect(markOf([])).toBeNull();
    expect(markOf(undefined)).toBeNull();
  });
});

describe('coverageLines', () => {
  it('says the same gap once', () => {
    const gap = { host: 'device:1', host_name: 'web', form: 'systemd' as const, reason: 'gap:edge_down' };
    expect(coverageLines({ state: 'partial', missing: [gap, { ...gap, from: 'x' }] }, t)).toHaveLength(1);
  });

  it('groups forms by host and cause while preserving distinct collection times', () => {
    const gap = { host: 'device:1', host_name: 'web', form: 'systemd' as const, reason: 'not_observed_yet' };
    const lines = coverageLines({ state: 'unobservable', missing: [
      gap, { ...gap, form: 'process' }, { ...gap, form: 'container' },
      { ...gap, host: 'device:2', host_name: 'db' }, { ...gap, reason: 'journal_denied' },
      { ...gap, to: '2026-11-01T09:30:00Z' }, { ...gap, to: '2026-11-01T10:00:00Z' },
    ] }, t, 'UTC', 'en');
    expect(lines).toHaveLength(5);
    for (const form of ['systemd', 'process', 'container']) expect(lines[0]).toContain('restarts:form.' + form);
    expect(lines[3]).toContain('09:30:00');
    expect(lines[4]).toContain('10:00:00');
    const [local] = coverageLines({ state: 'unobservable', missing: [gap] }, t, 'UTC', 'en', true);
    expect(local).toContain('restarts:coverage.missingData');
    expect(local).not.toContain(gap.host_name);
  });

  it('says when watching started over after a state reset', () => {
    const gap = { host: 'device:1', host_name: 'web', form: 'systemd' as const, reason: 'gap:state_reset', from: '2026-11-01T08:00:00Z', to: '2026-11-01T09:30:00Z' };
    const [line] = coverageLines({ state: 'partial', missing: [gap] }, t, 'UTC');
    expect(line).toContain('restarts:coverage.reason.gap_state_reset');
    expect(line).toContain('09:30:00');
  });

  it('falls back to the cluster reasons for pods', () => {
    const [line] = coverageLines({ state: 'unobservable', missing: [{ host: 'kube:1', host_name: 'c', form: 'pod', reason: 'forbidden' }] }, t);
    expect(line).toContain('errors:kube.reason.forbidden');
  });
});
