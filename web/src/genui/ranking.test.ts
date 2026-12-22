import { expect, it } from 'vitest';
import { uiArgs } from './format';
import { rendererSurface } from './surface';

const components = [
  { id: 'root', component: 'Section', title: '错误率 Top 5', children: ['tbl-1', 'other'] },
  { id: 'tbl-1', component: 'Table', columns: ['服务', '错误率'], rows: [['checkout-017', '32.07%']] },
  { id: 'other', component: 'Table', columns: ['服务'], rows: [['checkout-242']] },
];

it('maps only flagged original tables to renderer IDs without rewriting historical evidence', () => {
  const input = { components, presentation: { version: 1, snapshots: {}, ranking_conflicts: ['tbl-1', 'root', 'tbl-1'] } };
  const original = structuredClone(input);
  const { render, warnings } = rendererSurface(uiArgs(input)!);
  expect(render.components[1].id).not.toBe('tbl-1');
  expect([...warnings]).toEqual([render.components[1].id]);
  expect(input).toEqual(original);
});

it('filters malformed entries and ignores stale IDs even when they collide with a generated name', () => {
  const presentation = { version: 1, snapshots: {}, ranking_conflicts: [null, 42, {}, '', ' ', 'other', '_picus_0'] };
  const args = uiArgs({ components, presentation })!;
  expect(args.presentation?.ranking_conflicts).toEqual(['other', '_picus_0']);
  expect([...rendererSurface(args).warnings]).toEqual(['other']);
});

it('keeps snapshots without inferring warnings when the conflict list is missing or invalid', () => {
  const snapshots = { plot: { source: 'Prometheus' } };
  for (const ranking_conflicts of [undefined, 'tbl-1', { id: 'tbl-1' }]) {
    const args = uiArgs({ components, presentation: { version: 1, snapshots, ranking_conflicts } })!;
    expect(args.presentation?.snapshots).toEqual(snapshots);
    expect(rendererSurface(args).warnings.size).toBe(0);
  }
});
