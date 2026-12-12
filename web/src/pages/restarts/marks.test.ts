import { describe, expect, it, vi } from 'vitest';
import type { FormCoverage, RestartRecord } from './api';
import { markOf } from './RestartMark';
import { coverageLines, coverageRows } from './RestartsPanel';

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

describe('collection coverage', () => {
  const gap = { host: 'device:1', host_name: 'web', form: 'systemd' as const, reason: 'gap:read_failed' };
  const from = '2026-11-01T08:00:00Z';
  const to = '2026-11-01T09:30:00Z';

  it('groups only matching hosts and intervals, retaining unknown times and distinct starts', () => {
    const base: FormCoverage = { host: 'device:1', host_name: 'web', form: 'systemd', state: 'partial',
      first_observed_at: from, through: to, intervals: [{ from, to }] };
    const rows = coverageRows([
      base, { ...base, form: 'process' }, { ...base, form: 'container', first_observed_at: null },
      { ...base, host: 'device:2', host_name: 'db' }, { ...base, intervals: [] }, { ...base, through: null },
    ]);
    expect(rows).toHaveLength(5);
    expect(rows[0].types).toEqual(['systemd', 'process']);
    expect(rows[1].info.first_observed_at).toBeNull();
    expect(rows[4].info.through).toBeNull();
  });

  it('reports a cause once per host, including repeated interruptions of several types', () => {
    const { lines } = coverageLines({ forms: [], missing: [
      gap, { ...gap, from, to }, { ...gap, form: 'process' }, { ...gap, form: 'container' },
      { ...gap, host: 'device:2', host_name: 'db' }, { ...gap, reason: 'journal_denied' },
    ] }, t, 'en', false);
    expect(lines).toHaveLength(3);
    for (const form of ['systemd', 'process', 'container']) expect(lines[0]).toContain('restarts:form.' + form);
    const [local] = coverageLines({ forms: [], missing: [gap] }, t, 'en', true).lines;
    expect(local).not.toContain(gap.host_name);
  });

  it('falls back to the cluster reasons for pods', () => {
    const [line] = coverageLines({ forms: [], missing: [{ host: 'kube:1', host_name: 'c', form: 'pod', reason: 'forbidden' }] }, t, 'en', false).lines;
    expect(line).toContain('errors:kube.reason.forbidden');
  });
});
