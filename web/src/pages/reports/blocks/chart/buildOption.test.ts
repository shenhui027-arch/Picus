import { expect, it, vi } from 'vitest';
import { readChartTheme } from '../../../../ui/chart/theme';
import type { ChartBlockData, ChartKind } from '../../types';
import { compileChartOption } from './buildOption';
import { renderSingleChartSvg } from './ssrChart';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));

it('compiles only supported chart kinds and ignores raw options while rejecting callback fields', () => {
  const theme = readChartTheme();
  const opts = { resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };
  const data = {
    kind: 'bar' as const,
    categories: [{ label: 'checkout', value: 42 }],
    tooltip: { renderMode: 'html', formatter: '{a}' },
    graphic: [{ type: 'image', style: { image: '/external.png' } }],
  };
  const compiled = compileChartOption(data, theme, opts);
  expect(compiled?.option).toMatchObject({
    tooltip: { renderMode: 'richText', formatter: expect.any(Function) },
    series: [{ type: 'bar', data: [42] }],
  });
  expect(compiled?.option).not.toHaveProperty('graphic');

  const callback = vi.fn();
  const withCallback = { ...data, categories: [{ ...data.categories[0], formatter: callback }] };
  expect(compileChartOption(withCallback, theme, opts)).toBeNull();
  expect(callback).not.toHaveBeenCalled();

  const withUnknownKind = { ...data, kind: 'custom' as ChartKind, series: [{ label: 'checkout', points: [[0, 42]] as [number, number][] }] };
  expect(compileChartOption(withUnknownKind, theme, opts)).toBeNull();
});

it('uses the preset axes and colors and leaves missing observations out of the heatmap', () => {
  const theme = readChartTheme();
  const opts = { timezone: 'Asia/Shanghai', resolveSliceLabel: () => '' };
  const chart = compileChartOption({
    kind: 'line', palette: 'signals', axis_units: ['ratio', 's'], series: [
      { label: 'Errors', unit: 'ratio', points: [[1000, 0.01], [2000, null]] },
      { label: 'Latency', unit: 's', axis: 1, points: [[1000, 0.23], [2000, 0.25]] },
    ],
  }, theme, opts);
  expect(chart?.option).toMatchObject({
    yAxis: [{ name: '%', position: 'left' }, { name: 's', position: 'right' }],
    series: [
      { yAxisIndex: 0, data: [[1000, 0.01], [2000, null]], lineStyle: { color: theme.danger } },
      { yAxisIndex: 1, data: [[1000, 0.23], [2000, 0.25]], lineStyle: { color: theme.accent } },
    ],
  });
  const heatmap = compileChartOption({
    kind: 'heatmap', palette: 'heat', time_x: true, points: [
      { x: 1763956800000, y: '≤ 0.5', value: 7 },
      { x: 1763956800000, y: '≤ +Inf', value: 10 },
      { x: 1763956860000, y: '≤ 0.5' },
    ],
  }, theme, opts);
  expect(heatmap?.option).toMatchObject({
    visualMap: { inRange: { color: [theme.panel2, theme.accent] } },
    series: [{ data: [[0, 0, 7], [0, 1, 10]] }],
  });
});

it('uses integer intervals on the value axis of count charts', () => {
  const theme = readChartTheme();
  const opts = { resolveSliceLabel: () => '' };
  const chart = compileChartOption({
    kind: 'bar', categories: [{ label: '11-23', unit: 'count', value: 0 }, { label: '11-24', unit: 'count', value: 1 }],
  }, theme, opts);
  expect(chart?.option).toMatchObject({ yAxis: { minInterval: 1 } });
});

it('keeps interior nulls in the chart and draws separate segments in static export', async () => {
  const start = 1763956800000;
  const at = (minute: number) => start + 60_000 * minute;
  const data: ChartBlockData = {
    kind: 'line', palette: 'signals', axis_units: ['ratio', 'ms'], series: [
      { label: 'Errors', unit: 'ratio', points: [[at(0), 0], [at(9), 0], [at(10), null], [at(20), 0], [at(30), 0]] },
      { label: 'P99', unit: 'ms', axis: 1, points: [[at(0), 210], [at(9), 240], [at(10), null], [at(20), 320], [at(30), 420]] },
    ],
  };
  const opts = { resolveSliceLabel: () => '' };
  const compiled = compileChartOption(data, readChartTheme(), opts);
  expect(compiled?.option).toMatchObject({
    series: data.series!.map(s => ({ connectNulls: false, data: s.points })),
  });

  const rendered = await renderSingleChartSvg(data, { theme: 'light', width: 720, ...opts });
  expect(rendered?.svg).toBeDefined();
  const segments = Array.from(rendered!.svg.matchAll(/<path\b[^>]*\bd="([^"]+)"[^>]*\bstroke-width="2\.4"/g),
    path => path[1].match(/M/g)?.length);
  expect(segments).toEqual([2, 2]);
});
