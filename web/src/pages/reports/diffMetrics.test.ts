import type { TFunction } from 'i18next';
import { describe, expect, it } from 'vitest';
import {
  collectUnchangedBlocks,
  extractBlockMetricDeltas,
  extractHeaderMetricDeltas,
  isEmptyDiff,
  isMovedOnlyChange,
} from './diffMetrics';
import { projectExportBlock } from './exportPlan';
import type { HeaderDiff, ResolvedBlock, VersionDiff } from './types';

const tMock = ((key: string, opts?: { defaultValue?: string }) =>
  opts?.defaultValue ?? key) as unknown as TFunction<'reports'>;

const resolveLabel = (key?: string, fallback?: string) => fallback || key || '';

describe('diffMetrics', () => {
  it('compares frozen and display-only series in the same units, preserving gaps and polarity', () => {
    const trend = (line: object): ResolvedBlock => ({
      type: 'chart', key: 'latency', width: 'full', state: 'ok',
      data: { kind: 'line', series: [{ label: 'P99', polarity: 'lower_better', ...line }] },
    });
    const compare = (a: ResolvedBlock, b: ResolvedBlock) => extractBlockMetricDeltas(a, b, resolveLabel, tMock);
    const before = trend({ points: [[1, 900], [2, null]], unit: 'ms', original_points: [[1, 0.9], [2, null]], original_unit: 's' });
    const after = trend({ points: [[1, 1.1]], unit: 's' });
    const expected = {
      beforeText: '900 ms', afterText: '1.1 s', deltaText: '+200 ms', percentText: '+22.22%', direction: 'up', tone: 'bad',
    };
    expect(compare(before, after)).toMatchObject([expected]);
    expect(compare(projectExportBlock(before), projectExportBlock(after))).toEqual(compare(before, after));
    expect(compare(after, before)).toMatchObject([{
      deltaText: '−200 ms', percentText: '−18.18%', direction: 'down', tone: 'ok',
    }]);
    expect(compare(trend({ points: [[1, 900]], original_unit: 's', unit: 'ms' }), after)).toMatchObject([expected]);
    const rounded = trend({ points: [[1, 900]], unit: 'ms', original_points: [[1, 0.9004]], original_unit: 's' });
    expect(compare(rounded, after)).toMatchObject([{ beforeText: '900 ms', percentText: '+22.17%' }]);
    expect(compare(trend({ points: [[1, 900], [2, null]], unit: 'ms', original_points: [[0, 4], [2, 5]], original_unit: 's' }), after))
      .toMatchObject([expected]);
    expect(compare(before, trend({ points: [[1, 0.9]], unit: 's' }))).toEqual([]);
    expect(compare(before, trend({ points: [[1, 1.1]] }))).toMatchObject([{ direction: 'changed' }]);
  });

  it('keeps the primary series when a same-named secondary axis is added or removed', () => {
    const single: ResolvedBlock = {
      type: 'chart', key: 'trend', width: 'full', state: 'ok',
      data: { kind: 'line', unit: 'ms', series: [{ label: 'P99', points: [[1, 900]] }] },
    };
    const dual = { ...single, data: { kind: 'line', axis_units: ['s', '%'], series: [
      { label: 'P99 (s)', points: [[1, 1.1]] },
      { label: 'P99 (%)', axis: 1, points: [[1, 5]] },
    ] } };
    expect(extractBlockMetricDeltas(single, dual, resolveLabel, tMock)).toMatchObject([
      { kind: 'changed', deltaText: '+200 ms', percentText: '+22.22%' },
      { kind: 'added', afterText: '5.00%' },
    ]);
    expect(extractBlockMetricDeltas(dual, single, resolveLabel, tMock)).toMatchObject([
      { kind: 'changed', deltaText: '−200 ms', percentText: '−18.18%' },
      { kind: 'removed', beforeText: '5.00%' },
    ]);
    const reordered = { ...single, data: { kind: 'line', axis_units: ['s', '%'], series: [
      { label: 'P99', axis: 1, points: [[1, 6]] },
      { label: 'P99', axis: 0, points: [[1, 1.2]] },
    ] } };
    expect(extractBlockMetricDeltas(dual, reordered, resolveLabel, tMock)).toMatchObject([
      { kind: 'changed', deltaText: '+100 ms' },
      { kind: 'changed', deltaText: '+1.00 pp' },
    ]);
  });

  it('uses percentage points for custom ratios and matches legacy dual-axis labels across unit changes', () => {
    const chart = (unit: string, value: number): ResolvedBlock => ({
      type: 'chart', key: 'trend', width: 'full', state: 'ok',
      data: { kind: 'line', unit: '%', axis_units: ['%', unit], series: [
        { label: `P99 (${unit})`, axis: 1, points: [[1, value]], polarity: 'lower_better' },
      ] },
    });
    expect(extractBlockMetricDeltas(chart('ms', 900), chart('s', 1.1), resolveLabel, tMock)).toMatchObject([{
      deltaText: '+200 ms', percentText: '+22.22%', direction: 'up', tone: 'bad',
    }]);
    const stats = (field: object): ResolvedBlock => ({
      type: 'stats', key: 'share', width: 'full', state: 'ok',
      data: { items: [{ label: 'Share', ref: 'E1', of_ref: 'E2', pick: 'value', state: 'ok', polarity: 'higher_better', ...field }] },
    });
    const current = stats({ value: 15, unit: 'percent', original_unit: 'ratio' });
    const old = stats({ value: 12.5, unit: '%', original_unit: 'ratio', original_value: 0.125 });
    expect(extractBlockMetricDeltas(old, current, resolveLabel, tMock)).toMatchObject([{
      beforeText: '12.50%', afterText: '15.00%', deltaText: '+2.50 pp', percentText: '+20.00%', direction: 'up', tone: 'ok',
    }]);
  });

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
