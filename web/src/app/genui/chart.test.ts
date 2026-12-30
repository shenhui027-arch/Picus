import { describe, expect, it } from 'vitest';
import { chartData } from './ChartView';
import { readSnapshot } from '../../genui/evidence';
import { sparkPath } from '../../genui/figures';
import { sampleExtents } from '../../ui/chart/sampleRange';

const series = [
  { labels: { instance: 'a' }, points: [[1000, 1], [2000, 3], [3000, null]] as [number, number | null][] },
  { labels: { instance: 'b' }, points: [[1000, 5], [2000, 2]] as [number, number | null][] },
];

describe('chartData', () => {
  it('replays the source interval and breaks a sparkline without adding a selection target', () => {
    const component = { id: 'trend', component: 'Chart', kind: 'line', query: 'up' };
    const item = {
      labels: { instance: 'api' }, step_ms: 15_000, points: [[0, 0], [3_600_000, 1]],
      coverage: { queried: [0, 3_600_000], observed: [0, 3_600_000], partial: true, gaps: [[15_000, 3_585_000]] },
    };
    const snapshot = readSnapshot({ components: [component], presentation: { version: 1, snapshots: {
      trend: { start: 0, end: 3600, query: 'up', source: 'metrics', items: [item] },
    } } }, component)!;
    const replay = chartData({ kind: 'line', query: 'up' }, snapshot.items)!;
    expect(replay.series).toMatchObject([{ step_ms: 15_000, points: item.points, coverage: item.coverage }]);
    const path = sparkPath([0, 1], 120, 40, snapshot)!;
    expect(path.line.match(/M/g)).toHaveLength(2);
    expect(path.line).not.toContain('L');
    expect(path.coords).toHaveLength(2);
    expect(snapshot.items[0].points).toEqual(item.points);
  });

  it('draws query series over time for line and area', () => {
    const data = chartData({ kind: 'line', unit: 'percent', legend: '{{instance}}', query: 'up' }, series, [0, 900000])!;
    expect(data.window).toEqual([0, 900000]);
    expect(data.time_x).toBe(true);
    expect(data.series?.map(s => s.label)).toEqual(['a', 'b']);
    expect(chartData({ kind: 'area', query: 'up' }, [])).toBeNull();
  });

  it('takes the latest value of each series for bars and pies', () => {
    expect(chartData({ kind: 'bar', legend: '{{instance}}', query: 'up' }, series)!.categories?.map(c => [c.label, c.value])).toEqual([['a', 3], ['b', 2]]);
    expect(chartData({ kind: 'donut', items: [{ label: 'ok', value: 7 }] }, null)!.slices).toEqual([{ label: 'ok', value: 7, unit: undefined }]);
    expect(chartData({ kind: 'stacked_bar', items: [{ label: 'x', value: 1, series: 's' }] }, null)!.stack).toBe(true);
  });

  it('shows one value on gauges', () => {
    expect(chartData({ kind: 'gauge', value: 73 }, null)!.field?.value).toBe(73);
    expect(chartData({ kind: 'gauge', value: 73 }, null)!.unit).toBe('%');
    expect(chartData({ kind: 'line', unit: 'percent', query: 'up' }, series)!.unit).toBe('%');
    expect(chartData({ kind: 'progress', query: 'up', legend: '{{instance}}' }, series.slice(0, 1))!.field?.value).toBe(3);
    expect(chartData({ kind: 'progress', query: 'up' }, series)).toBeNull();
    expect(chartData({ kind: 'gauge' }, null)).toBeNull();
  });
});

it('retains the last observed P99 in a new heat bucket and replays the historical mean unchanged', () => {
  const props = { kind: 'heatmap' as const, query: 'p99', legend: '{{instance}}' };
  expect(chartData(props, series, undefined, 'last')?.points?.map(p => p.value)).toEqual([3, 2]);
  expect(chartData(props, series)?.points?.map(p => p.value)).toEqual([2, 3.5]);
});

it('counts overlapping windows once per series, preserving zeroes and gaps', () => {
  const extents = sampleExtents({ start: 0, end: 9, source: 'test', query: 'p99', items: [
    { labels: {}, points: [[1, 0], [2, 7], [3, null], [4, 100], [5, 2]] },
    { labels: { host: 'missing' }, points: [[1, null], [4, 3]] },
  ] }, [[1, 2], [2, 3], [5, 5]]);
  expect(extents).toEqual([{ labels: {}, count: 3, min: 0, max: 7 }]);
});
