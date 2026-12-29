import { expect, it, vi } from 'vitest';
import { readChartTheme } from '../../../../ui/chart/theme';
import { chartReveal } from '../../../../ui/chart/echartsCore';
import { formatMetricValue, formatRelativePercent, formatScaledValue, formatSignedDelta, pickScale } from '../../format';
import type { ChartBlockData, ChartKind } from '../../types';
import { compileChartOption, type ChartBlockDataExt } from '../../../../ui/chart/buildOption';
import { seriesSampling } from '../../../../ui/chart/seriesSampling';
import { classifySeries, reportChartTheme } from '../../../../ui/chart/reportChartTheme';
import { renderSingleChartSvg } from './ssrChart';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));

it('maps rendered marks to their original rows through grouping, filtering and aggregation', () => {
  const rows = (data: ChartBlockData) => compileChartOption(data, readChartTheme(), {
    resolveSliceLabel: (key, label) => label ?? key ?? '',
  })?.sourceRows;
  const bars = compileChartOption({ kind: 'stacked_bar', categories: [
    { label: 'api', series: 'west', value: 2 }, { label: 'api', series: 'east', value: 4 },
    { label: 'api', series: 'west', value: 6 }, { label: 'web', series: 'east', value: 0 },
  ] }, readChartTheme(), { resolveSliceLabel: () => '' });
  expect(bars?.option.series).toMatchObject([{ name: 'west', data: [8, null] }, { name: 'east', data: [4, 0] }]);
  expect(bars?.sourceRows?.(0, 0)).toEqual([0, 2]);
  expect(bars?.sourceRows?.(0, 1)).toEqual([]); // padding for a missing group
  expect(bars?.sourceRows?.(1, 1)).toEqual([3]); // a real zero
  const pie = rows({ kind: 'pie', slices: [0, 1, 9, 2, 4, 7, 3].map(value => ({ label: String(value), value })) });
  expect(pie?.(0, 0)).toEqual([2]);
  expect(pie?.(0, 4)).toEqual([3, 1]);
  expect(rows({ kind: 'heatmap', points: [
    { x: 1, y: 'api' }, { x: 2, y: 'api', value: 0 },
  ] })?.(0, 0)).toEqual([1]);
  expect(rows({ kind: 'scatter', points: [
    { series: 'a', x: 1, y: 4 }, { series: 'b', x: 1, y: 9 }, { series: 'a', x: 2, y: 3 },
  ] })?.(0, 1)).toEqual([2]);
  const flow = rows({ kind: 'sankey', links: [
    { from: 'a', to: 'b', value: 2 }, { from: 'a', to: 'a', value: 9 },
    { from: 'a', to: 'b', value: 1 }, { from: 'b', to: 'c', value: 1 },
  ] });
  expect(flow?.(0, 0, 'edge')).toEqual([0, 2]);
  expect(flow?.(0, 1, 'node')).toEqual([0, 2, 3]);
});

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
    series: [{ type: 'bar', data: [42], itemStyle: { borderRadius: 0 } }],
  });
  expect(compiled?.option).not.toHaveProperty('graphic');

  const callback = vi.fn();
  const withCallback = { ...data, categories: [{ ...data.categories[0], formatter: callback }] };
  expect(compileChartOption(withCallback, theme, opts)).toBeNull();
  expect(callback).not.toHaveBeenCalled();

  const withUnknownKind = {
    ...data,
    kind: 'custom' as ChartKind,
    series: [{ label: 'checkout', points: [[0, 42]] as [number, number][] }],
  };
  expect(compileChartOption(withUnknownKind, theme, opts)).toBeNull();
});

it('renders dual-unit series as stacked sub-grids with non-semantic categorical colors and single-hue heatmap', () => {
  const rt = reportChartTheme('screen-dark');
  const opts = { timezone: 'Asia/Shanghai', resolveSliceLabel: () => '' };
  const base = 1763956800000;
  const chart = compileChartOption(
    {
      kind: 'line',
      palette: 'signals',
      axis_units: ['ratio', 's'],
      series: [
        {
          label: 'Errors',
          unit: 'ratio',
          points: [
            [base, 0.01],
            [base + 60_000, 0.02],
            [base + 120_000, 0.015],
          ],
        },
        {
          label: 'Latency',
          unit: 's',
          axis: 1,
          points: [
            [base, 0.23],
            [base + 60_000, 0.25],
            [base + 120_000, 0.24],
          ],
        },
      ],
    },
    rt,
    opts,
  );
  expect(chart?.option).toMatchObject({
    grid: [expect.any(Object), expect.any(Object)],
    yAxis: [
      { name: '%', gridIndex: 0 },
      { name: 'ms', gridIndex: 1 },
    ],
    series: [
      { type: 'line', yAxisIndex: 0, xAxisIndex: 0, lineStyle: { color: rt.colors.categorical[0] } },
      { type: 'line', yAxisIndex: 1, xAxisIndex: 1, lineStyle: { color: rt.colors.categorical[1] } },
    ],
  });

  const heatmap = compileChartOption(
    {
      kind: 'heatmap',
      palette: 'heat',
      time_x: true,
      points: [
        { x: 1763956800000, y: '≤ 0.5', value: 7 },
        { x: 1763956800000, y: '≤ +Inf', value: 10 },
        { x: 1763956860000, y: '≤ 0.5' },
      ],
    },
    rt,
    opts,
  );
  expect(heatmap?.option).toMatchObject({
    visualMap: { inRange: { color: rt.colors.sequential } },
    series: [{ data: [[0, 0, 7], [0, 1, 10]] }],
  });
});

it('uses integer intervals on the value axis of count charts', () => {
  const theme = readChartTheme();
  const opts = { resolveSliceLabel: () => '' };
  const chart = compileChartOption(
    {
      kind: 'bar',
      categories: [
        { label: '11-23', unit: 'count', value: 0 },
        { label: '11-24', unit: 'count', value: 1 },
      ],
    },
    theme,
    opts,
  );
  expect(chart?.option).toMatchObject({ yAxis: { minInterval: 1 } });
});

it('keeps binary availability ticks distinct for A2UI and report replay', () => {
  const compiled = compileChartOption(
    { kind: 'line', series: [{ label: 'up', unit: '', points: [[0, 1], [1, 0], [2, 1], [3, 0]] }] },
    readChartTheme(),
    { resolveSliceLabel: () => '' },
  );
  expect(compiled?.option).toMatchObject({ yAxis: { minInterval: 1 } });
});

it('keeps interior nulls in the chart and draws separate segments in static export', async () => {
  const start = 1763956800000;
  const at = (minute: number) => start + 60_000 * minute;
  const data: ChartBlockData = {
    kind: 'line',
    palette: 'signals',
    axis_units: ['ratio', 'ms'],
    series: [
      {
        label: 'Errors',
        unit: 'ratio',
        points: [
          [at(0), 0],
          [at(9), 0],
          [at(10), null],
          [at(20), 0],
          [at(30), 0],
        ],
      },
      {
        label: 'P99',
        unit: 'ms',
        axis: 1,
        points: [
          [at(0), 210],
          [at(9), 240],
          [at(10), null],
          [at(20), 320],
          [at(30), 420],
        ],
      },
    ],
  };
  const opts = { resolveSliceLabel: () => '' };
  const compiled = compileChartOption(data, reportChartTheme('screen-dark'), opts);
  expect(compiled?.option).toMatchObject({
    series: data.series!.map(s => ({ connectNulls: false, data: s.points })),
  });

  const rendered = await renderSingleChartSvg(data, { theme: 'light', width: 720, ...opts });
  expect(rendered?.svg).toBeDefined();
  const segments = Array.from(
    rendered!.svg.matchAll(/<path\b[^>]*\bd="([^"]+)"[^>]*\bstroke-width="1\.67"/g),
    path => path[1].match(/M/g)?.length,
  );
  expect(segments).toEqual([2, 2]);
});

it('uses the light sequential palette on a non-white light canvas', () => {
  const chart = compileChartOption(
    { kind: 'heatmap', palette: 'heat', points: [{ x: 1, y: 'api', value: 7 }] },
    { ...readChartTheme(), scheme: 'light', bg: '#ebecee' },
    { resolveSliceLabel: key => key ?? '' },
  );
  expect(chart?.option.visualMap).toMatchObject({ inRange: { color: reportChartTheme('screen-light').colors.sequential } });
});

it('provides reportChartTheme across all modes with >=11px screen fonts and non-semantic categorical colors', () => {
  const modes = ['screen-dark', 'screen-light', 'print-a4', 'slide-16x9'] as const;
  const forbiddenStatusColors = new Set(['#4ade80', '#0b7a53', '#fbbf24', '#b45309', '#f87171', '#c62828', '#dc2626', '#059669', '#d97706']);
  for (const mode of modes) {
    const t = reportChartTheme(mode);
    expect(t.fontSize.tick).toBeGreaterThanOrEqual(11);
    expect(t.fontSize.label).toBeGreaterThanOrEqual(11);
    expect(t.fontSize.annotation).toBeGreaterThanOrEqual(11);
    expect(t.colors.categorical).toHaveLength(5);
    for (const status of [t.colors.ok, t.colors.warn, t.colors.bad]) {
      expect(t.colors.categorical).not.toContain(status);
    }
    for (const c of t.colors.categorical) {
      expect(forbiddenStatusColors.has(c.toLowerCase())).toBe(false);
    }
  }
  expect(reportChartTheme('slide-16x9').fontSize.tick).toBeGreaterThanOrEqual(12);
});

it('keeps share labels legible when the screen palette uses bright fills', () => {
  const theme = reportChartTheme('screen-dark');
  const chart = compileChartOption({ kind: 'pie', slices: [{ value: 1 }, { value: 2 }] }, theme, { resolveSliceLabel: () => '' });
  expect(chart?.option.series).toMatchObject([
    { label: { show: true, color: theme.colors.background } },
    { label: { show: true, color: theme.colors.background } },
  ]);
});

it('unifies axis unit and decimal precision via pickScale and never mixes units on one axis', () => {
  const percentScale = pickScale([0, 0.25], 'ratio');
  expect(formatScaledValue(0, percentScale, false)).toBe('0.00');
  expect(formatScaledValue(0.25, percentScale, true)).toBe('25.00%');

  const secScale = pickScale([0.9, 1.02], 's');
  expect(secScale).toEqual({ divisor: 1, unit: 's', digits: 2 });
  expect(formatScaledValue(0.9, secScale, false)).toBe('0.90');
  expect(formatScaledValue(1.02, secScale, false)).toBe('1.02');

  const msScale = pickScale([0.12, 0.48], 's');
  expect(msScale).toEqual({ divisor: 0.001, unit: 'ms', digits: 0 });
  expect(formatScaledValue(0.12, msScale, false)).toBe('120');

  const countScale = pickScale([4200, 12480], 'count');
  expect(countScale).toEqual({ divisor: 1000, unit: 'K', digits: 1 });
  expect(formatScaledValue(12480, countScale, true)).toBe('12.5K');

  const base = 1763956800000;
  const compiled = compileChartOption(
    {
      kind: 'line',
      unit: 's',
      series: [
        {
          label: 'P99',
          unit: 's',
          points: [
            [base, 0.9],
            [base + 60_000, 1.02],
            [base + 120_000, 0.95],
          ],
        },
      ],
    },
    reportChartTheme('screen-dark'),
    { resolveSliceLabel: () => '' },
  );
  const yAxis = compiled?.option.yAxis as { name?: string; axisLabel?: { formatter: (v: number) => string } };
  expect(yAxis.name).toBe('s');
  expect(yAxis.axisLabel?.formatter(0.9)).toBe('0.90');
  expect(yAxis.axisLabel?.formatter(1.02)).toBe('1.02');
});

it('classifies and degrades empty, zero, flat, and sparse series without giant misleading charts', async () => {
  const start = 1763956800000;
  const at = (m: number) => start + m * 60_000;
  const opts = { resolveSliceLabel: () => '' };
  const rt = reportChartTheme('screen-dark');

  const shape = (points: [number, number | null][]) => classifySeries(seriesSampling({ points, step_ms: 60_000 }));
  expect(shape([])).toBe('empty');
  expect(shape([[at(0), 0], [at(1), 0], [at(2), 0]])).toBe('zero');
  expect(shape([[at(0), 507], [at(1), 508], [at(2), 509], [at(3), 508]])).toBe('flat');
  expect(shape([[at(0), 10], [at(30), 900]])).toBe('sparse');

  // 1. empty
  const emptyData: ChartBlockDataExt = {
    kind: 'line',
    window: [at(0), at(30)],
    series: [{ label: 'P99', points: [[at(0), null]] }],
  };
  const emptyCompiled = compileChartOption(emptyData, rt, opts);
  expect(emptyCompiled?.degraded?.shape).toBe('empty');
  expect(emptyCompiled?.height).toBe(48);

  // 2. zero
  const zeroData: ChartBlockData = {
    kind: 'line',
    unit: '%',
    series: [{ label: 'Error rate', unit: '%', step_ms: 300_000, points: [[at(0), 0], [at(5), 0], [at(10), 0], [at(15), 0]] }],
  };
  const zeroCompiled = compileChartOption(zeroData, rt, opts);
  expect(zeroCompiled?.degraded?.shape).toBe('zero');
  expect(zeroCompiled?.height).toBe(48);
  const zeroSvg = await renderSingleChartSvg(zeroData, { theme: 'light', width: 640, ...opts });
  expect(zeroSvg?.height).toBe(48);

  // 3. flat
  const flatData: ChartBlockData = {
    kind: 'line',
    unit: 'ms',
    series: [{ label: 'P99', unit: 'ms', step_ms: 300_000, points: [[at(0), 507], [at(5), 508], [at(10), 509], [at(15), 508]] }],
  };
  const flatCompiled = compileChartOption(flatData, rt, opts);
  expect(flatCompiled?.degraded?.shape).toBe('flat');
  expect(flatCompiled?.height).toBe(56);
  const flatSvg = await renderSingleChartSvg(flatData, { theme: 'light', width: 640, ...opts });
  expect(flatSvg?.height).toBe(56);
  expect(flatSvg?.svg).toContain('<path');

  // 4. sparse (2 points across 30 min -> scatter dots only, never a connecting line)
  const sparseData: ChartBlockDataExt = {
    kind: 'line',
    unit: 'ms',
    window: [at(0), at(30)],
    series: [{ label: 'P99', unit: 'ms', step_ms: 60_000, points: [[at(0), 120], [at(30), 960]] }],
  };
  const sparseCompiled = compileChartOption(sparseData, rt, opts);
  expect(sparseCompiled?.degraded?.shape).toBe('sparse');
  expect(sparseCompiled?.option).toMatchObject({
    series: [{ type: 'scatter', data: [[at(0), 120], [at(30), 960]] }],
  });
});

it('keeps source gaps, unknown cadence, irregular observations and thinned continuous data distinct', async () => {
  const start = Date.parse('2026-11-25T10:00:00Z');
  const end = start + 3_600_000;
  const window: [number, number] = [start, end];
  const points: [number, number][] = [[start, 0], [end, 0]];
  const data: ChartBlockData = { kind: 'area', window, series: [{ label: 'Errors', step_ms: 15_000, points }] };
  const opts = { resolveSliceLabel: () => '' };
  const compile = (chart: ChartBlockData) => compileChartOption(chart, reportChartTheme('screen-dark'), opts)!;
  const gapped = compile(data);
  expect(gapped.samplingNotice).toBe('gaps');
  expect(gapped.option.series).toMatchObject([{ type: 'scatter', data: points }]);
  const rendered = await renderSingleChartSvg(data, { ...opts, language: 'zh-CN', theme: 'light', width: 640 });
  expect(rendered?.svg).toContain('部分时段缺测');
  const series = data.series![0];
  const legacy = compile({ ...data, series: [{ ...series, step_ms: undefined }] });
  expect(legacy.samplingNotice).toBe('unknownStep');
  expect(legacy.option.series).toMatchObject([{ type: 'scatter', data: points }]);

  const coverage = { queried: window, observed: window, partial: false, gaps: [] };
  for (const control of [
    { ...series, step_ms: end - start },
    { ...series, coverage },
    { ...series, sampling: 'irregular' as const, step_ms: undefined },
  ]) {
    const compiled = compile({ ...data, series: [control] });
    expect(compiled.samplingNotice).toBeUndefined();
    expect(compiled.option.series).toMatchObject([{ type: 'line', data: points }]);
  }
  const thinned: [number, number][] = [[start, 0], [start + 600_000, 0], [end, 0]];
  const interior = compile({ ...data, series: [{ ...series, points: thinned,
    coverage: { ...coverage, partial: true, gaps: [[start + 900_000, start + 900_000]] } }] });
  expect(interior.degraded).toBeUndefined();
  expect(interior.option.series).toMatchObject([{ connectNulls: false,
    data: [thinned[0], thinned[1], [start + 900_000, null], thinned[2]] }]);
  expect(thinned).toHaveLength(3);
  expect(compile({ ...data, series: [{ label: 'Legacy', points: thinned }] }).degraded).toBeUndefined();
});

it('breaks lines across sampling gaps, uses endLabel for <=4 series, and clusters event annotations', () => {
  const start = 1763956800000;
  const at = (m: number) => start + m * 60_000;
  const broken = seriesSampling({
    points: [
      [at(0), 10],
      [at(1), 12],
      [at(10), 90],
      [at(11), 15],
    ],
    step_ms: 60_000,
  });
  expect(broken.plot.some(([, v]) => v === null)).toBe(true);

  const data: ChartBlockDataExt = {
    kind: 'line',
    unit: 'ms',
    threshold: { ref: 't', pick: 'thr', value: 50, unit: 'ms', state: 'ok' },
    annotations: [
      { at: at(5), kind: 'alert', label: 'Alert fired' },
      { at: at(5) + 5_000, kind: 'restart', label: 'Restart' },
    ],
    series: [
      {
        label: 'ruoyi',
        step_ms: 60_000,
        points: [
          [at(0), 10],
          [at(1), 12],
          [at(2), 11],
          [at(10), 90],
          [at(11), 13],
        ],
      },
    ],
  };
  const compiled = compileChartOption(data, reportChartTheme('screen-dark'), {
    resolveSliceLabel: () => '',
    showPeakMarker: true,
  });
  expect(compiled?.usesEndLabel).toBe(true);
  const series0 = (compiled?.option.series as Record<string, unknown>[])[0];
  expect(series0.endLabel).toMatchObject({ show: true });
  expect(series0.connectNulls).toBe(false);
  expect(series0.markPoint).toBeDefined();
  expect(compiled?.option.visualMap).toBeDefined();
  const markLineData = (series0.markLine as { data: Record<string, unknown>[] }).data;
  expect(markLineData.some(item => typeof item.xAxis === 'number')).toBe(true);
});

it('marks the exact selected instant separately from clustered frozen event lines', () => {
  const start = Date.parse('2026-11-26T10:00:00Z');
  const data: ChartBlockData = {
    kind: 'line', window: { start: '2026-11-26T10:00:00Z', end: '2026-11-26T10:10:00Z' },
    annotations: [{ at: '2026-11-26T10:01:00Z', kind: 'restart' }],
    series: [{ label: 'CPU', points: [[start + 30000, 1], [start + 120000, 7]] }],
  };
  const compiled = compileChartOption(data, reportChartTheme('screen-dark'), {
    resolveSliceLabel: () => '', selectedAt: start + 61000,
  });
  expect(compiled?.option.xAxis).toMatchObject({ min: start, max: start + 600000 });
  const lines = (compiled?.option.series as { markLine: { data: { xAxis: number }[] } }[])[0].markLine.data;
  expect(lines.map(line => line.xAxis)).toEqual([start + 60000, start + 61000]);
});

it('separates right-edge incident markArea and event markLine labels without clipping', () => {
  const start = Date.parse('2026-12-19T00:00:00Z');
  const end = Date.parse('2026-12-19T04:00:00Z');
  const data: ChartBlockData = {
    kind: 'line',
    window: { start: '2026-12-19T00:00:00Z', end: '2026-12-19T04:00:00Z' },
    highlight: { start: end - 16 * 60_000, end },
    annotations: [
      { at: end - 15 * 60_000, kind: 'onset', label: '异常最早变化' },
      { at: end - 14 * 60_000, kind: 'alert', label: '告警' },
    ],
    series: [{ label: 'avail', points: [[start, 6.5], [end - 15 * 60_000, 33.52], [end - 60_000, 6.8]] }],
  };
  const compiled = compileChartOption(data, reportChartTheme('screen-dark'), {
    resolveSliceLabel: () => '',
    width: 420,
    labels: { incidentWindow: '故障时窗', eventsCount: n => `${n} 个事件` },
  });
  const series0 = (compiled?.option.series as Record<string, unknown>[])[0];
  const markAreaData = (series0.markArea as { data: [{ label: Record<string, unknown> }, unknown][] }).data;
  const markLineData = (series0.markLine as { data: { label: Record<string, unknown> }[] }).data;
  expect(markAreaData[0][0].label).toMatchObject({ position: 'top', align: 'right' });
  expect(markLineData).toHaveLength(1);
  expect(markLineData[0].label).toMatchObject({ rotate: 0, align: 'right', position: 'end' });
  expect((markLineData[0].label.formatter as () => string)()).toBe('2 个事件');
  expect(markLineData[0].label.distance).toBeGreaterThan(Number(markAreaData[0][0].label.distance) + Number(markAreaData[0][0].label.fontSize));
  expect(series0.markPoint).toMatchObject({ label: { position: 'bottom' } });
});

it('replaces gauge with bullet bar and 2-4 slice pie/donut with 100% proportional bar', () => {
  const rt = reportChartTheme('screen-dark');
  const opts = { resolveSliceLabel: (k?: string, fb?: string) => fb ?? k ?? '' };

  const bullet = compileChartOption(
    { kind: 'gauge', field: { ref: 'disk', pick: 'usage', value: 86.4, unit: '%', state: 'ok' } },
    rt,
    opts,
  );
  expect(bullet?.option).toMatchObject({
    series: [{ type: 'bar', data: [86.4], itemStyle: { color: rt.colors.categorical[0], borderRadius: 0 } }],
  });

  const propBar = compileChartOption(
    {
      kind: 'donut',
      slices: [
        { key: 'pass', label: 'Pass', value: 39 },
        { key: 'fail', label: 'Fail', value: 3 },
      ],
    },
    rt,
    opts,
  );
  expect(propBar?.option).toMatchObject({
    series: [
      { type: 'bar', stack: 'share', itemStyle: { color: rt.colors.ok, borderRadius: 0 } },
      { type: 'bar', stack: 'share', itemStyle: { color: rt.colors.bad, borderRadius: 0 } },
    ],
  });
  expect(chartReveal(bullet!.option)).toBe('horizontal');
  expect(chartReveal(propBar!.option)).toBe('horizontal');
  const single = compileChartOption({ kind: 'pie', slices: [{ label: 'API', value: 5 }] }, rt, opts);
  expect(chartReveal(single!.option)).toBe('radial');
  const vertical = compileChartOption({ kind: 'bar', categories: [{ label: 'API', value: 5 }] }, rt, opts);
  expect(chartReveal(vertical!.option)).toBe('vertical');
});

it('formats numbers according to §3.7 rules including Unicode minus and 0.00%', () => {
  expect(formatMetricValue(0, 'ratio')).toBe('0.00%');
  expect(formatMetricValue(42.1, '%')).toBe('42.10%');
  expect(formatMetricValue('2.5%')).toBe('2.50%');
  expect(formatMetricValue('<0.1%')).toBe('<0.1%');
  expect(formatMetricValue(0.000621, 'ratio')).toBe('0.06%');
  expect(formatMetricValue(0.507, 's')).toBe('507 ms');
  expect(formatMetricValue(7.41, 's')).toBe('7.41 s');
  expect(formatSignedDelta(-0.37, 's')).toBe('\u2212370 ms');
  expect(formatRelativePercent(-0.04)).toBe('\u22124.00%');
});

it('colours the part of a line above its threshold with closed intervals and writes annotations in the report language', async () => {
  const t0 = Date.parse('2026-11-25T19:20:00Z');
  const data: ChartBlockData = {
    kind: 'line',
    unit: 's',
    threshold: { ref: 't', pick: 'thr', value: 0.5, unit: 's', state: 'ok' },
    highlight: { start: t0 + 20 * 60_000, end: t0 + 30 * 60_000 },
    series: [{
      label: 'api',
      unit: 's',
      points: Array.from({ length: 40 }, (_, i) => [t0 + i * 60_000, i > 20 && i < 30 ? 0.9 : 0.1 + (i % 3) * 0.01] as [number, number]),
    }],
  };
  const opts = { resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };
  const rtDark = reportChartTheme('screen-dark');
  const rtLight = reportChartTheme('screen-light');
  const compiled = compileChartOption(data, rtDark, opts);
  const visualMap = (compiled?.option as { visualMap?: { pieces: Record<string, unknown>[] } }).visualMap;
  // ECharts builds the gradient from finite piece edges; an open-ended pair makes it throw.
  expect(visualMap?.pieces).toHaveLength(2);
  for (const piece of visualMap?.pieces ?? []) {
    expect(Number.isFinite((piece.gt ?? piece.gte) as number)).toBe(true);
    expect(Number.isFinite(piece.lte as number)).toBe(true);
  }
  expect(visualMap?.pieces).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ lte: 0.5, color: rtDark.colors.categorical[0] }),
      expect.objectContaining({ gt: 0.5, color: rtDark.colors.bad }),
    ]),
  );
  // Series must not override visualMap with an explicit lineStyle/itemStyle color.
  const series0 = (compiled?.option.series as Record<string, unknown>[])[0];
  expect(series0.lineStyle).not.toHaveProperty('color');
  expect(series0.itemStyle).toBeUndefined();

  const rendered = await renderSingleChartSvg(data, { ...opts, theme: 'light', width: 660, height: 250, language: 'zh-CN' });
  expect(rendered?.svg).toContain('故障时窗');
  expect(rendered?.svg).not.toContain('Incident');
  expect(rendered?.svg).not.toContain('Threshold');
  expect(rendered?.svg).toContain('<linearGradient');
  expect(rendered?.svg).toContain(rtLight.colors.bad);
  expect(rendered?.svg).toContain(rtLight.colors.categorical[0]);
});

it('keeps below-threshold lines in series color, handles all-over-threshold without throwing, and keeps 30d stacked bars vertical', async () => {
  const t0 = Date.parse('2026-11-25T19:20:00Z');
  const opts = { resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };
  const rtDark = reportChartTheme('screen-dark');
  const rtLight = reportChartTheme('screen-light');

  const belowData: ChartBlockData = {
    kind: 'line',
    unit: 's',
    threshold: { ref: 't', pick: 'thr', value: 1.0, unit: 's', state: 'ok' },
    series: [{
      label: 'api',
      unit: 's',
      points: Array.from({ length: 10 }, (_, i) => [t0 + i * 60_000, 0.2 + (i % 3) * 0.05] as [number, number]),
    }],
  };
  const belowCompiled = compileChartOption(belowData, rtDark, opts);
  expect((belowCompiled?.option as { visualMap?: unknown }).visualMap).toBeUndefined();
  expect((belowCompiled?.option.series as { lineStyle?: { color?: string } }[])[0].lineStyle?.color).toBe(
    rtDark.colors.categorical[0],
  );
  const belowSvg = await renderSingleChartSvg(belowData, { ...opts, theme: 'light', width: 660, height: 250 });
  expect(belowSvg?.svg).not.toContain(rtLight.colors.bad);

  // Every point exceeding threshold still yields strictly finite closed intervals and never throws.
  const allOverData: ChartBlockData = {
    kind: 'line',
    unit: 'ms',
    threshold: { ref: 't', pick: 'thr', value: 100, unit: 'ms', state: 'ok' },
    series: [{
      label: 'api',
      unit: 'ms',
      points: Array.from({ length: 10 }, (_, i) => [t0 + i * 60_000, 150 + i * 10] as [number, number]),
    }],
  };
  const allOverCompiled = compileChartOption(allOverData, rtDark, opts);
  const vm = (allOverCompiled?.option as { visualMap?: { pieces: Record<string, unknown>[] } }).visualMap;
  expect(vm?.pieces).toHaveLength(2);
  for (const piece of vm?.pieces ?? []) {
    expect(Number.isFinite((piece.gt ?? piece.gte) as number)).toBe(true);
    expect(Number.isFinite(piece.lte as number)).toBe(true);
  }
  const allOverSvg = await renderSingleChartSvg(allOverData, { ...opts, theme: 'light', width: 660, height: 250 });
  expect(allOverSvg?.svg).toContain(rtLight.colors.bad);

  // 30 daily buckets in stacked_bar stay vertical unless horizontal orientation is requested.
  const stacked30d = compileChartOption(
    {
      kind: 'stacked_bar',
      unit: 'count',
      categories: Array.from({ length: 30 }, (_, i) => ({
        label: `11-${String(i + 1).padStart(2, '0')}`,
        series: 'P2',
        value: i % 3,
        unit: 'count',
      })),
    },
    rtDark,
    opts,
  );
  expect(stacked30d?.option).toMatchObject({
    xAxis: { type: 'category' },
    yAxis: { type: 'value' },
  });
});

it('keeps a usable legend when endpoints collide or the label gutter crowds the plot', () => {
  const chart = (ends: number[], width = 774, hiddenSeries?: Set<string>) => compileChartOption({
    kind: 'line', unit: '%', scale: 'percent_fixed',
    series: ends.map((end, i) => ({
      label: `hadoop10${i + 1}`,
      points: Array.from({ length: 12 }, (_, j) => [1763956800000 + j * 60000, end + (j - 11) / 2] as [number, number]),
    })),
  }, reportChartTheme('screen-dark'), { compact: true, width, externalLegend: true, hiddenSeries, resolveSliceLabel: () => '' });
  const crowded = [63.3, 93.4, 67.6];
  expect(chart(crowded)?.usesEndLabel).toBe(false);
  const toggled = chart(crowded, 774, new Set(['hadoop103']));
  expect(toggled?.usesEndLabel).toBe(false);
  expect(toggled?.option.legend).toMatchObject({ selected: { hadoop103: false } });
  expect(chart([15, 47, 93])?.usesEndLabel).toBe(true);
  expect(chart([15, 47, 93], 390)?.usesEndLabel).toBe(false);
});

it('switches a narrow chart to horizontal bars and legend-named lines', () => {
  const theme = readChartTheme();
  const base = { resolveSliceLabel: () => '' };
  const bars: ChartBlockData = {
    kind: 'bar',
    categories: ['gateway', 'checkout', 'payment', 'inventory', 'notify'].map((label, i) => ({ label, unit: 'count', value: i + 1 })),
  };
  const wide = compileChartOption(bars, theme, base)?.option as { xAxis: { type: string } };
  const narrow = compileChartOption(bars, theme, { ...base, narrow: true })?.option as { xAxis: { type: string } };
  expect(wide.xAxis.type).toBe('category');
  expect(narrow.xAxis.type).toBe('value');

  const start = 1763956800000;
  const line: ChartBlockData = {
    kind: 'line',
    series: [
      { label: 'p99', unit: 'ms', points: Array.from({ length: 12 }, (_, i) => [start + i * 60_000, 100 + i] as [number, number]) },
    ],
  };
  expect(compileChartOption(line, theme, base)?.usesEndLabel).toBe(true);
  expect(compileChartOption(line, theme, { ...base, narrow: true })?.usesEndLabel).toBe(false);
});

it('uses ordinal axis labels and tooltips for frozen sparklines with no timestamps', () => {
  const opts = { resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };
  const option = compileChartOption({ kind: 'line', time_x: false, series: [{ label: 'samples',
    points: [[0, 2], [1, 5], [2, 3], [3, 1], [4, 8], [5, 3]] }] }, readChartTheme(), opts)?.option;
  expect(option?.xAxis).toMatchObject({ type: 'value', minInterval: 1 });
  const axis = option?.xAxis as { axisLabel: { formatter: (n: number) => string } };
  expect(axis.axisLabel.formatter(2)).toBe('3');
  const tooltip = option?.tooltip as { formatter: (items: unknown[]) => string };
  expect(tooltip.formatter([{ value: [2, 3], seriesIndex: 0 }])).toContain('#3');
});
