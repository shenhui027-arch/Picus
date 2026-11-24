import { expect, it, vi } from 'vitest';
import { readChartTheme } from '../../../../ui/chart/theme';
import type { ChartKind } from '../../types';
import { compileChartOption } from './buildOption';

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
