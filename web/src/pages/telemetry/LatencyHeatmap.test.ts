import { expect, it } from 'vitest';
import { buildLatencyGrid, latencyCell, latencyCellPaint } from './LatencyHeatmap';
import { tracesHref } from './links';

it('uses the same accent hue at all positive request volumes', () => {
  const theme = { panel2: '#181820', accent: '#a78bfa' };
  const low = latencyCellPaint(theme, 1, 5_000);
  const high = latencyCellPaint(theme, 5_000, 5_000);
  expect(latencyCellPaint(theme, 0, 5_000)).toEqual({ color: theme.panel2, opacity: 1 });
  expect(low.color).toBe(theme.accent);
  expect(low.opacity).toBeGreaterThan(0);
  expect(low.opacity).toBeLessThan(high.opacity);
  expect(high).toEqual({ color: theme.accent, opacity: 1 });
});

it('keeps missing buckets and whole missing slots distinct from measured zeros', () => {
  const end = Date.parse('2026-12-03T10:06:00Z');
  const grid = buildLatencyGrid([
    { upper_ms: 250, points: [[end - 120_000, null], [end, 0]] },
  ], [end - 180_000, end], 60);

  expect(grid.rows[0].counts).toEqual([null, null, 0]);
  expect(latencyCell(grid, 0, 0).count).toBeNull();
  expect(latencyCell(grid, 2, 0).count).toBe(0);
});

it('drills down for the preceding sample window with both span-duration bounds', () => {
  const t = Date.parse('2026-12-03T10:05:00Z');
  const grid = buildLatencyGrid([
    { upper_ms: 100, points: [[t, 1]] },
    { upper_ms: 250, points: [[t, 6]] },
    { upper_ms: null, points: [[t, 2]] },
  ], [t - 120_000, t + 60_000], 60);
  const cell = latencyCell(grid, 1, 1);
  expect(cell).toEqual({ start: t / 1000 - 60, end: t / 1000, minMs: 100, maxMs: 250, count: 6 });
  const link = (bucket: typeof cell) => new URL(tracesHref('checkout', undefined, {
    namespace: 'shop', environment: 'prod', from: bucket.start, to: bucket.end,
    minDurationMs: bucket.minMs, maxDurationMs: bucket.maxMs, scope: 'span',
  }), 'http://localhost').searchParams;
  expect(Object.fromEntries(link(cell))).toEqual({
    tab: 'traces', service: 'checkout', namespace: 'shop', environment: 'prod',
    min: '100', max: '250', scope: 'span', from: String(t / 1000 - 60), to: String(t / 1000),
  });
  expect(link(latencyCell(grid, 1, 2)).has('max')).toBe(false);
});
