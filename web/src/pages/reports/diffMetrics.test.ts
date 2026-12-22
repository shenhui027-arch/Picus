import type { TFunction } from 'i18next';
import { describe, expect, it } from 'vitest';
import {
  collectUnchangedBlocks,
  extractBlockMetricDeltas,
  extractHeaderMetricDeltas,
  isEmptyDiff,
  isMovedOnlyChange,
} from './diffMetrics';
import type { HeaderDiff, ResolvedBlock, VersionDiff } from './types';

const tMock = ((key: string, opts?: { defaultValue?: string }) =>
  opts?.defaultValue ?? key) as unknown as TFunction<'reports'>;

const resolveLabel = (key?: string, fallback?: string) => fallback || key || '';

describe('diffMetrics', () => {
  it('computes signed deltas, percentage change, cross-unit conversion, and polarity tones for stats', () => {
    const before: ResolvedBlock = {
      key: 'metrics',
      type: 'stats',
      width: 'full',
      state: 'ok',
      data: {
        items: [
          { label: 'P99', ref: 'e1', pick: 'latest', value: 500, unit: 'ms', polarity: 'lower_better', state: 'ok' },
          { label: 'Error rate', ref: 'e2', pick: 'latest', value: 0.02, unit: 'ratio', polarity: 'lower_better', state: 'ok' },
          { label: 'Throughput', ref: 'e3', pick: 'latest', value: 1000, unit: 'rps', polarity: 'higher_better', state: 'ok' },
          { label: 'Dropped metric', ref: 'e4', pick: 'latest', value: 4, unit: 'count', state: 'ok' },
        ],
      },
    };
    const after: ResolvedBlock = {
      key: 'metrics',
      type: 'stats',
      width: 'full',
      state: 'ok',
      data: {
        items: [
          { label: 'P99', ref: 'e1', pick: 'latest', value: 1.5, unit: 's', polarity: 'lower_better', state: 'ok' },
          { label: 'Error rate', ref: 'e2', pick: 'latest', value: 0.01, unit: 'ratio', polarity: 'lower_better', state: 'ok' },
          { label: 'Throughput', ref: 'e3', pick: 'latest', value: 1250, unit: 'rps', polarity: 'higher_better', state: 'ok' },
          { label: 'New metric', ref: 'e5', pick: 'latest', value: 7, unit: 'count', state: 'ok' },
        ],
      },
    };

    const deltas = extractBlockMetricDeltas(before, after, resolveLabel, tMock);
    const byKey = new Map(deltas.map(d => [d.key, d]));

    expect(byKey.get('P99')).toMatchObject({
      kind: 'changed',
      direction: 'up',
      tone: 'bad',
      deltaText: '+1 s',
      percentText: '+200.00%',
    });
    expect(byKey.get('Error rate')).toMatchObject({
      kind: 'changed',
      direction: 'down',
      tone: 'ok',
      deltaText: '\u22121.00 pp',
      percentText: '\u221250.00%',
    });
    expect(byKey.get('Throughput')).toMatchObject({
      kind: 'changed',
      direction: 'up',
      tone: 'ok',
      deltaText: '+250 rps',
      percentText: '+25.00%',
    });
    expect(byKey.get('Dropped metric')).toMatchObject({
      kind: 'removed',
      direction: 'down',
      tone: 'bad',
      deltaText: '\u22124',
    });
    expect(byKey.get('New metric')).toMatchObject({
      kind: 'added',
      direction: 'up',
      tone: 'ok',
      deltaText: '+7',
    });
  });

  it('omits relative percentage when baseline is zero', () => {
    const header: HeaderDiff = {
      before: {
        title: 'v1',
        status: 'ready',
        badges: [{ label: 'Errors', ref: 'e1', pick: 'latest', value: 0, unit: 'count', polarity: 'lower_better', state: 'ok' }],
      },
      after: {
        title: 'v2',
        status: 'ready',
        badges: [{ label: 'Errors', ref: 'e1', pick: 'latest', value: 5, unit: 'count', polarity: 'lower_better', state: 'ok' }],
      },
    };

    const deltas = extractHeaderMetricDeltas(header, resolveLabel);
    expect(deltas).toHaveLength(1);
    expect(deltas[0]).toMatchObject({
      deltaText: '+5',
      percentText: undefined,
      direction: 'up',
      tone: 'bad',
    });
  });

  it('extracts table and series deltas and identifies empty/moved/unchanged blocks', () => {
    const bTable: ResolvedBlock = {
      key: 'svc',
      type: 'table',
      width: 'full',
      state: 'ok',
      data: {
        columns: [{ key: 'name' }, { key: 'error_rate' }, { key: 'p99_seconds' }],
        rows: [{ name: 'gateway', error_rate: 0.04, p99_seconds: 0.5 }],
      },
    };
    const aTable: ResolvedBlock = {
      key: 'svc',
      type: 'table',
      width: 'full',
      state: 'ok',
      data: {
        columns: [{ key: 'name' }, { key: 'error_rate' }, { key: 'p99_seconds' }],
        rows: [{ name: 'gateway', error_rate: 0.01, p99_seconds: 0.25 }],
      },
    };
    const tableDeltas = extractBlockMetricDeltas(bTable, aTable, resolveLabel, tMock);
    expect(tableDeltas).toHaveLength(2);
    expect(tableDeltas[0]).toMatchObject({ tone: 'ok', direction: 'down', percentText: '\u221275.00%' });
    expect(tableDeltas[1]).toMatchObject({ tone: 'ok', direction: 'down', percentText: '\u221250.00%' });

    const emptyDiff: VersionDiff = { from: 1, to: 2, blocks: [] };
    expect(isEmptyDiff(emptyDiff)).toBe(true);
    expect(isEmptyDiff({ from: 1, to: 2, blocks: [{ key: 'a', changes: ['moved'], before_index: 0, after_index: 1 }] })).toBe(false);

    expect(isMovedOnlyChange({ key: 'a', changes: ['moved'] })).toBe(true);
    expect(isMovedOnlyChange({ key: 'a', changes: ['moved', 'changed'] })).toBe(false);

    const unchanged = collectUnchangedBlocks(
      [{ key: 'k2', changes: ['changed'] }],
      [
        { key: 'k1', type: 'stats', width: 'full', state: 'ok' },
        { key: 'k2', type: 'text', width: 'full', state: 'ok' },
        { key: 'k3', type: 'timeline', width: 'full', state: 'ok' },
      ],
    );
    expect(unchanged.map(b => b.key)).toEqual(['k1', 'k3']);
  });
});
