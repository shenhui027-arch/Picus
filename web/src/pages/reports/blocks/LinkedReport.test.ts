import { expect, it } from 'vitest';
import type { ChartItem } from '../../../../packages/ui/src/chartSelection';
import { projectLinks } from '../../../genui/linkedData';
import type { ResolvedBlock } from '../types';
import { reportFigure } from './LinkedReport';

const origin = { id: 42, version: 3, key: 'a' };
const report = (a: unknown, b: unknown, table = false) => {
  const blocks = new Map<string, { block: ResolvedBlock; source: string }>();
  for (const [key, data] of [['a', a], ['b', b]] as const) {
    const type = table && key === 'a' ? 'table' : 'chart';
    blocks.set(key, { block: { type, key, data, state: 'ok', width: 'full' }, source: 'Prometheus' });
  }
  return { id: 42, version: 3, scope: 'report:42:3', blocks };
};

it('links only the pinned report rows and their matching marks in both directions', () => {
  const binding = { ref: 'E2', tool: 'query_promql', row_keys: ['a'.repeat(64), 'b'.repeat(64)] };
  const data = report({ rows: [{}, {}], binding }, { kind: 'bar', categories: [{}, {}],
    binding: { ...binding, row_keys: [...binding.row_keys].reverse() } }, true);
  const row: ChartItem = { origin, key: 'rows:0', label: '', detail: '', slice: { field: 'rows', rows: [0] } };
  const mark: ChartItem = { ...row, origin: { ...origin, key: 'b' }, slice: { field: 'marks', rows: [1] } };
  const a = reportFigure(data, 'a', [row])!, b = reportFigure(data, 'b', [mark])!;
  expect([...projectLinks(a, [b]).rows]).toEqual([0]);
  expect([...projectLinks(b, [a]).rows]).toEqual([1]);
  for (const patch of [{ id: 43 }, { version: 4 }, { key: 'deleted' }]) {
    const stale = reportFigure(data, 'a', [{ ...row, origin: { ...origin, ...patch } }])!;
    expect(projectLinks(b, [stale]).rows.size).toBe(0);
  }
});

it('uses only the preserved series identity, actual samples and matching source of a frozen chart', () => {
  const data = (id: string) => ({ kind: 'line', series: [
    { label: 'cart', labels: { picus_identity: id.repeat(64) }, points: [[1, 9], [2, null], [3, 12]] },
  ] });
  const item: ChartItem = { origin, key: 'range', label: '', detail: '', range: [1, 3], slice: { field: 'series', rows: [0] } };
  const same = report(data('a'), data('a')), different = report(data('a'), data('b'));
  const a = reportFigure(same, 'a', [item])!;
  expect(projectLinks(reportFigure(same, 'b', [])!, [a]).ranges).toEqual([[1, 1], [3, 3]]);
  expect(projectLinks(reportFigure(different, 'b', [])!, [a]).ranges).toEqual([]);
  same.blocks.get('b')!.source = 'other';
  expect(projectLinks(reportFigure(same, 'b', [])!, [a]).ranges).toEqual([]);
});
