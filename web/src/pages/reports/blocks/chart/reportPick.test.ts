import { expect, it, vi } from 'vitest';
import { readChartTheme } from '../../../../ui/chart/theme';
import type { ChartBlockData } from '../../types';
import { compileChartOption } from '../../../../ui/chart/buildOption';
import { reportSelection } from './reportPick';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));

function setup(data: ChartBlockData) {
  const resolveSliceLabel = (key?: string, label?: string) => label ?? key ?? '';
  const compiled = compileChartOption(data, readChartTheme(), { resolveSliceLabel })!;
  const options = { resolveSliceLabel, compiled, title: () => 'gateway', timezone: 'UTC', hidden: new Set(['hidden']) };
  const pick = { items: [], select: vi.fn(), clear: vi.fn() };
  return { ...reportSelection(data, pick, options), pick };
}

it('keeps the observed span of visible samples, preserves zero and ignores empty gaps', () => {
  const { timeSelection, pick } = setup({ kind: 'line', time_x: false, series: [
    { label: 'api', points: [[1, 0], [2, null], [3, 8], [5, 99]] },
    { label: 'hidden', points: [[2, 123]] },
  ] });
  timeSelection!.onSelect(1.5, 2.5, false);
  expect(pick.select).not.toHaveBeenCalled();
  timeSelection!.onSelect(3.1, 0.9, true);
  expect(pick.select).toHaveBeenCalledWith({
    axis: 'category', timezone: 'UTC', samples: [
      { key: '1', series: 'api', value: 0 }, { key: '2', series: 'api', value: null }, { key: '3', series: 'api', value: 8 },
    ],
    label: 'gateway', key: 'span:1,3', range: [1, 3], detail: '1 – 3 · api · 0 – 8 · n=2',
  }, true);
  timeSelection!.onSelect(4.9, 4.9, false);
  expect(pick.select).toHaveBeenLastCalledWith(expect.objectContaining({ range: [5, 5] }), false);
  timeSelection!.onClear();
  expect(pick.clear).toHaveBeenCalledOnce();
});

it('keeps synthetic plot breaks out of a replay selection', () => {
  const points: [number, number][] = [[0, 0], [15_000, 1], [3_600_000, 2]];
  const { timeSelection, pick } = setup({ kind: 'line', series: [{ label: 'api', step_ms: 15_000, points }] });
  timeSelection!.onSelect(20_000, 60_000, false);
  expect(pick.select).not.toHaveBeenCalled();
  timeSelection!.onSelect(0, 3_600_000, false);
  expect(pick.select).toHaveBeenCalledWith(expect.objectContaining({
    samples: points.map(([at, value]) => ({ at, value, series: 'api', unit: undefined })),
  }), false);
});

it('selects only the real slices of a collapsed donut mark after sorting and filtering', () => {
  const { onMark, pick } = setup({ kind: 'donut', slices: [0, 1, 9, 2, 4, 7, 3].map(value => ({ label: 's' + value, value })) });
  onMark!(0, 4, undefined, false);
  expect(pick.select).toHaveBeenCalledWith({
    key: 'rows:1,3', label: 'gateway', detail: 's1 · 1 / s2 · 2', pointKeys: ['1', '3'],
    samples: [{ key: '1', series: 's1', value: 1 }, { key: '3', series: 's2', value: 2 }],
  }, false);
});

it('uses original scatter coordinates and rejects missing dated heatmap cells', () => {
  const { scatterSelection, pick } = setup({ kind: 'scatter', points: [
    { x: 1, y: 3 }, { x: 3, y: 0, series: 'api' }, { x: 2, y: 5 },
  ] });
  scatterSelection!.onSelect([1, 1], true);
  expect(pick.select).toHaveBeenCalledWith({
    key: 'rows:1', label: 'gateway', detail: 'api · (3, 0)', pointKeys: ['1'],
    samples: [{ key: '1', series: 'api · x', value: 3 }, { key: '1', series: 'api · y', value: 0 }],
  }, true);
  const start = Date.parse('2026-12-12T09:00:00Z');
  const heat = setup({ kind: 'heatmap', points: [
    { x: start, y: 'a', value: 0 }, { x: start, y: 'missing' }, { x: start + 1000, y: 'b', value: 123 },
    { x: start + 2000, y: 'missing' },
  ] });
  heat.timeSelection!.onSelect(start + 2000, start + 2000, false);
  expect(heat.pick.select).not.toHaveBeenCalled();
  heat.timeSelection!.onSelect(start, start, false);
  const [item] = heat.pick.select.mock.calls[0];
  expect(item.detail).toContain('a) · 0');
  expect(item.detail).not.toMatch(/missing|123/);
});
