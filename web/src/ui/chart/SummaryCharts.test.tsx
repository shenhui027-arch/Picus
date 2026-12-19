import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import ui from '../../locales/en/ui.json';
import uiZh from '../../locales/zh-CN/ui.json';
import { TooltipProvider } from '../Tooltip';
import * as EChartMod from './EChart';
import { renderChartToSvgString, visualMapFlags } from './echartsCore';
import { contrastInk, resolveToneColor } from './chartUtils';
import { getExportChartTheme } from './exportTheme';
import { readChartTheme } from './theme';
import {
  aggregateTrendRange,
  FunnelChart,
  HierarchyTreemapChart,
  HorizontalBarChart,
  InteractiveChartFrame,
  KpiSparkCard,
  MatrixHeatmapChart,
  MetricGauge,
  QuadrantScatterChart,
  RadarCompareChart,
  SankeyFlowChart,
  StatusHeatmapChart,
  TimelineWaterfallChart,
  TrendComboChart,
} from './SummaryCharts';

async function withUi(node: React.ReactNode, lng: 'en' | 'zh-CN' = 'en') {
  const i18n = createInstance();
  await i18n.init({
    lng,
    fallbackLng: false,
    resources: { en: { ui }, 'zh-CN': { ui: uiZh } },
  });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider>{node}</TooltipProvider>
    </I18nextProvider>,
  );
}

it('resolves info tone to theme.info instead of series[1]', () => {
  const theme = readChartTheme();
  expect(theme.info).toBeTruthy();
  expect(resolveToneColor(theme, 'info')).toBe(theme.info);
  expect(resolveToneColor(theme, 'info')).not.toBe(theme.series[1]);
  expect(theme.gridLine).toBeTruthy();
  expect(theme.sequential).toHaveLength(5);
  expect(theme.okSoft).toBeTruthy();
  expect(theme.warnSoft).toBeTruthy();
  expect(theme.badSoft).toBeTruthy();
});

it('classifies piecewise vs continuous visualMap options accurately', () => {
  expect(visualMapFlags({})).toEqual({ hasPiecewise: false, hasContinuous: false });
  expect(visualMapFlags({ visualMap: { type: 'piecewise', pieces: [] } })).toEqual({
    hasPiecewise: true,
    hasContinuous: false,
  });
  expect(visualMapFlags({ visualMap: { min: 0, max: 10 } })).toEqual({
    hasPiecewise: false,
    hasContinuous: true,
  });
  expect(
    visualMapFlags({ visualMap: [{ type: 'piecewise' }, { type: 'continuous' }] }),
  ).toEqual({ hasPiecewise: true, hasContinuous: true });
});

it('renders empty state honestly when trend dates are empty', async () => {
  const html = await withUi(
    <TrendComboChart sourceKey="empty" dates={[]} series={[]} ariaLabel="Empty trend" />,
  );
  expect(html).toContain('No data');
});

it('aggregates TrendComboChart brush ranges according to aggregate semantics', () => {
  expect(
    aggregateTrendRange({ type: 'bar', data: [10, 20, null, 30] }, 0, 3),
  ).toEqual({ mode: 'sum', value: 60 });
  expect(
    aggregateTrendRange({ type: 'line', yAxisIndex: 1, data: [10, 20, 30] }, 0, 2),
  ).toEqual({ mode: 'avg', value: 20 });
  const avgRes = aggregateTrendRange({ type: 'line', aggregate: 'avg', data: [0.5, 0.7, 0.9] }, 0, 2);
  expect(avgRes.mode).toBe('avg');
  expect(avgRes.value).toBeCloseTo(0.7, 10);
  expect(
    aggregateTrendRange({ type: 'line', aggregate: 'last', data: [4, 8, null] }, 0, 2),
  ).toEqual({ mode: 'last', value: 8 });
  expect(
    aggregateTrendRange({ type: 'line', aggregate: 'none', data: [1, 2, 3] }, 0, 2),
  ).toEqual({ mode: 'none', value: null });
});

it('tucks InteractiveChartFrame hint into a micro tooltip button instead of inline standing text', async () => {
  const html = await withUi(
    <InteractiveChartFrame
      title="Trend"
      hint="Drag to brush"
      table={<table><tbody><tr><td>42</td></tr></tbody></table>}
    >
      <div data-chart-canvas="">canvas</div>
    </InteractiveChartFrame>,
  );
  expect(html).toContain('data-chart-canvas');
  expect(html).toContain('aria-label="Drag to brush"');
  expect(html).not.toContain('>Drag to brush<');
  expect(html).toContain('aria-label="Switch chart and data table"');
  expect(html).toContain('aria-pressed="false"');
});

it('renders horizontal bar empty text and populated toolbar', async () => {
  const emptyHtml = await withUi(
    <HorizontalBarChart sourceKey="h-empty" items={[]} ariaLabel="Services" emptyText="None yet" />,
  );
  expect(emptyHtml).toContain('None yet');

  const populatedHtml = await withUi(
    <HorizontalBarChart
      sourceKey="h-ok"
      items={[{ key: 'api', label: 'api', value: 12 }]}
      ariaLabel="Services"
      unit="docs"
    />,
  );
  expect(populatedHtml).toContain('aria-label="Switch chart and data table"');
  expect(populatedHtml).toContain('aria-label="Services"');
});

it('renders KpiSparkCard honestly for null values and handles delta polarity', async () => {
  const missingHtml = await withUi(
    <KpiSparkCard label="Error rate" value={null} unit="%" visual={{ kind: 'spark', data: [null, null] }} />,
  );
  expect(missingHtml).toContain('—');
  expect(missingHtml).not.toContain('0%');

  const upBadHtml = await withUi(
    <KpiSparkCard
      label="MTTR"
      value={18.5}
      unit="m"
      delta={{ ratio: 0.25, polarity: 'up-bad', label: 'vs 7d' }}
      visual={{ kind: 'spark', data: [10, 12, null, 18.5], tone: 'bad' }}
      onClick={() => {}}
    />,
  );
  expect(upBadHtml).toContain('18.5');
  expect(upBadHtml).toContain('+25%');
  expect(upBadHtml).toContain('text-bad-text');
  expect(upBadHtml).toContain('<button');
});

it('renders MetricGauge as a 220deg meter with honest null readout and target tick', async () => {
  const emptyHtml = await withUi(<MetricGauge value={null} label="Cache hit" unit="%" />);
  expect(emptyHtml).toContain('role="meter"');
  expect(emptyHtml).toContain('—');
  expect(emptyHtml).not.toContain('aria-valuenow');

  const populatedHtml = await withUi(
    <MetricGauge
      value={72}
      min={0}
      max={100}
      target={80}
      bands={[
        { from: 0, to: 50, tone: 'bad' },
        { from: 50, to: 80, tone: 'warn' },
        { from: 80, to: 100, tone: 'ok' },
      ]}
      unit="%"
      label="Cache hit"
    />,
  );
  expect(populatedHtml).toContain('aria-valuenow="72"');
  expect(populatedHtml).toContain('72');
  expect(populatedHtml).toContain('<line');
});

it('renders new chart components cleanly including Radar <3 dims fallback and localized labels', async () => {
  const quadHtml = await withUi(
    <QuadrantScatterChart
      sourceKey="q"
      points={[{ key: 'a', label: 'svc-a', x: 12, y: 80 }]}
      xName="Calls"
      yName="P95"
      xThreshold={10}
      yThreshold={50}
      quadrantLabels={{ topRight: 'Critical' }}
      ariaLabel="Latency quadrant"
    />,
  );
  expect(quadHtml).toContain('aria-label="Latency quadrant"');

  const matrixHtml = await withUi(
    <MatrixHeatmapChart
      sourceKey="m"
      xLabels={['00', '01']}
      yLabels={['Mon']}
      cells={[{ x: 0, y: 0, value: 0 }, { x: 1, y: 0, value: null }]}
      ariaLabel="Hourly activity"
    />,
  );
  expect(matrixHtml).toContain('aria-label="Hourly activity"');

  const discreteHtml = await withUi(
    <StatusHeatmapChart
      sourceKey="s"
      xLabels={['cpu']}
      yLabels={['host-1']}
      cells={[{ x: 0, y: 0, status: 'ok' }]}
      ariaLabel="Checks"
    />,
  );
  expect(discreteHtml).toContain('aria-label="Checks"');

  const funnelHtml = await withUi(
    <FunnelChart
      sourceKey="f"
      stages={[
        { key: 'raw', label: 'Raw', value: 100 },
        { key: 'inc', label: 'Incidents', value: 12 },
      ]}
      mode="compression"
      ariaLabel="Noise funnel"
    />,
  );
  expect(funnelHtml).toContain('aria-label="Noise funnel"');

  const radarFallbackHtml = await withUi(
    <RadarCompareChart
      sourceKey="r2"
      dimensions={[
        { key: 'a', label: 'A', max: 100 },
        { key: 'b', label: 'B', max: 100 },
      ]}
      series={[{ key: 's1', name: 'Prod', values: [80, null] }]}
      ariaLabel="Two dims"
    />,
    'zh-CN',
  );
  expect(radarFallbackHtml).toContain('至少需要 3 个维度才能绘制雷达图');
  expect(radarFallbackHtml).toContain('—');

  const hierarchyHtml = await withUi(
    <HierarchyTreemapChart
      sourceKey="h"
      nodes={[{ key: 'api', name: 'api', value: 42 }]}
      ariaLabel="Code size"
    />,
  );
  expect(hierarchyHtml).toContain('aria-label="Switch hierarchy view"');

  const wfHtml = await withUi(
    <TimelineWaterfallChart
      sourceKey="wf"
      originMs={0}
      rows={[{ key: 'r1', label: 'step-1', startMs: 0, endMs: 500 }]}
      ariaLabel="Execution"
    />,
    'zh-CN',
  );
  expect(wfHtml).toContain('aria-label="Execution"');
  expect(wfHtml).not.toContain('>Offset<');
  expect(wfHtml).not.toContain('>Duration<');

  const sankeyHtml = await withUi(
    <SankeyFlowChart
      sourceKey="sk"
      nodes={[{ key: 'a', name: 'Gateway' }, { key: 'b', name: 'API' }]}
      links={[{ source: 'a', target: 'b', value: 0, placeholder: true }]}
      ariaLabel="Flow"
    />,
    'zh-CN',
  );
  expect(sankeyHtml).toContain('aria-label="Flow"');
  expect(sankeyHtml).not.toContain('>Source<');
  expect(sankeyHtml).not.toContain('>Target<');
});

it('renders new ECharts 6 series types cleanly via SSR SVG', async () => {
  const radarSvg = await renderChartToSvgString(
    {
      radar: { indicator: [{ name: 'A', max: 100 }, { name: 'B', max: 100 }, { name: 'C', max: 100 }] },
      series: [{ type: 'radar', data: [{ name: 's1', value: [80, null, 45] }] }],
    },
    240,
    180,
  );
  expect(radarSvg).toContain('<svg');

  const funnelSvg = await renderChartToSvgString(
    {
      series: [{ type: 'funnel', data: [{ name: 'Raw', value: 100 }, { name: 'Filtered', value: 20 }] }],
    },
    240,
    180,
  );
  expect(funnelSvg).toContain('<svg');

  const treemapSvg = await renderChartToSvgString(
    {
      series: [{ type: 'treemap', data: [{ name: 'root', value: 10, children: [{ name: 'a', value: 6 }, { name: 'b', value: 4 }] }] }],
    },
    240,
    180,
  );
  expect(treemapSvg).toContain('<svg');

  const sunburstSvg = await renderChartToSvgString(
    {
      series: [{ type: 'sunburst', data: [{ name: 'root', children: [{ name: 'a', value: 6 }, { name: 'b', value: 4 }] }] }],
    },
    240,
    180,
  );
  expect(sunburstSvg).toContain('<svg');

  const heatmapSvg = await renderChartToSvgString(
    {
      grid: { top: 10, left: 30, right: 10, bottom: 40 },
      xAxis: { type: 'category', data: ['00', '01'] },
      yAxis: { type: 'category', data: ['Mon'] },
      visualMap: { type: 'continuous', min: 0, max: 10, inRange: { color: ['#162033', '#dce9ff'] } },
      series: [
        {
          type: 'heatmap',
          data: [
            { value: [0, 0, 0] },
            { value: [1, 0, '-'], itemStyle: { color: 'transparent', borderColor: '#333638', borderType: 'dashed', borderWidth: 1 } },
          ],
        },
      ],
    },
    240,
    180,
  );
  expect(heatmapSvg).toContain('<svg');
  // Real 0 cell receives the lowest sequential ramp color while missing '-' cell stays transparent.
  expect(heatmapSvg.toLowerCase()).toContain('rgb(22,32,51)');
  expect(heatmapSvg.toLowerCase()).toContain('fill="none"');
});

function wcagContrast(a: string, b: string): number {
  const rgb = (hex: string): [number, number, number] => {
    const m = /^#([\da-f]{2})([\da-f]{2})([\da-f]{2})$/i.exec(hex.trim());
    if (!m) throw new Error(`Expected 6-digit hex, got ${hex}`);
    return [parseInt(m[1], 16), parseInt(m[2], 16), parseInt(m[3], 16)];
  };
  const lum = ([r, g, bl]: [number, number, number]) => {
    const ch = (v: number) => {
      const s = v / 255;
      return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * ch(r) + 0.7152 * ch(g) + 0.0722 * ch(bl);
  };
  const l1 = lum(rgb(a));
  const l2 = lum(rgb(b));
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

it('selects WCAG-compliant contrastInk across light and dark chart palettes', () => {
  for (const mode of ['light', 'dark'] as const) {
    const theme = getExportChartTheme(mode);
    const swatches = [...theme.sequential, theme.ok, theme.warn, theme.danger, theme.accent];
    for (const bg of swatches) {
      const ink = contrastInk(bg, theme);
      expect(wcagContrast(bg, ink), `${mode} ink ${ink} on ${bg}`).toBeGreaterThanOrEqual(4.5);
    }
  }
  const dark = getExportChartTheme('dark');
  expect(contrastInk('rgba(220, 233, 255, 0.9)', dark)).toBe(dark.bg);
});

it('looks up HierarchyTreemapChart click targets by _key instead of dataIndex', async () => {
  let captured: EChartMod.EChartProps | undefined;
  const spy = vi.spyOn(EChartMod, 'EChart').mockImplementation(props => {
    captured = props;
    return <div data-mock-echart="" />;
  });
  try {
    const onNodeClick = vi.fn();
    const targetChild = { key: 'child-a2', name: 'child-a2', value: 18 };
    await withUi(
      <HierarchyTreemapChart
        sourceKey="tree-key"
        nodes={[
          { key: 'parent-a', name: 'parent-a', children: [{ key: 'child-a1', name: 'child-a1', value: 12 }, targetChild] },
          { key: 'parent-b', name: 'parent-b', value: 20 },
        ]}
        onNodeClick={onNodeClick}
        ariaLabel="Hierarchy"
      />,
    );
    expect(captured?.onMark).toBeTypeOf('function');
    // Misleading dataIndex 0 would have resolved parent-a before the _key fix.
    captured!.onMark!(0, 0, undefined, false, { _key: 'child-a2' });
    expect(onNodeClick).toHaveBeenCalledTimes(1);
    expect(onNodeClick).toHaveBeenCalledWith('child-a2', targetChild);
    const series = (captured!.option.series as { data: { label?: { color?: string } }[] }[])[0];
    expect(series.data[0].label?.color).toBeTruthy();
  } finally {
    spy.mockRestore();
  }
});

it('preserves KpiSparkCard skeleton heights across delta, visuals, and footnote without animate-pulse', async () => {
  const sparkHtml = await withUi(
    <KpiSparkCard
      label="Errors"
      value={12}
      delta={{ ratio: 0.1, label: 'vs 7d' }}
      visual={{ kind: 'spark', data: [1, 2, 3], height: 34 }}
      footnote="Last 24h"
      loading
    />,
  );
  expect(sparkHtml).not.toContain('animate-pulse');
  expect((sparkHtml.match(/ui-skeleton/g) ?? []).length).toBeGreaterThanOrEqual(4);
  expect(sparkHtml).toContain('height:34px');

  const gaugeHtml = await withUi(
    <KpiSparkCard
      label="SLA"
      value={0.99}
      visual={{ kind: 'gauge', ratio: 0.99 }}
      loading
    />,
  );
  expect(gaugeHtml).not.toContain('animate-pulse');
  expect((gaugeHtml.match(/ui-skeleton/g) ?? []).length).toBeGreaterThanOrEqual(2);

  const barHtml = await withUi(
    <KpiSparkCard
      label="Quota"
      value={42}
      visual={{ kind: 'bar', ratio: 0.42, label: 'Used' }}
      loading
    />,
  );
  expect(barHtml).not.toContain('animate-pulse');
  expect((barHtml.match(/ui-skeleton/g) ?? []).length).toBeGreaterThanOrEqual(4);
});

it('deduplicates SankeyFlowChart nodes, aggregates duplicate edges, and filters invalid values', async () => {
  let captured: EChartMod.EChartProps | undefined;
  const spy = vi.spyOn(EChartMod, 'EChart').mockImplementation(props => {
    captured = props;
    return <div data-mock-echart="" />;
  });
  try {
    await withUi(
      <SankeyFlowChart
        sourceKey="sk-clean"
        nodes={[
          { key: 'a', name: 'Gateway' },
          { key: 'a', name: 'Gateway dup' },
          { key: 'b', name: 'API' },
          { key: 'c', name: 'DB' },
        ]}
        links={[
          { source: 'a', target: 'b', value: 10 },
          { source: 'a', target: 'b', value: 25 },
          { source: 'a', target: 'b', value: Number.NaN },
          { source: 'a', target: 'b', value: Number.POSITIVE_INFINITY },
          { source: 'a', target: 'b', value: -5 },
          { source: 'a', target: 'a', value: 9 },
          { source: 'a', target: 'ghost', value: 4 },
          { source: 'b', target: 'c', value: 0 },
          { source: 'b', target: 'c', value: 0, placeholder: true },
        ]}
        ariaLabel="Clean flow"
      />,
    );
    const series = (captured!.option.series as { data: { name: string }[]; links: { source: string; target: string; value: number }[] }[])[0];
    expect(series.data.map(n => n.name)).toEqual(['a', 'b', 'c']);
    expect(series.links).toHaveLength(2);
    expect(series.links[0]).toMatchObject({ source: 'a', target: 'b', value: 35 });
    expect(series.links[1]).toMatchObject({ source: 'b', target: 'c' });
    expect(Number.isFinite(series.links[1].value)).toBe(true);
    expect(series.links[1].value).toBeGreaterThan(0);
  } finally {
    spy.mockRestore();
  }
});

it('guards MetricGauge bands and TimelineWaterfallChart rows against NaN values', async () => {
  const gaugeHtml = await withUi(
    <MetricGauge
      value={50}
      bands={[
        { from: Number.NaN, to: 40, tone: 'bad' },
        { from: 40, to: Number.POSITIVE_INFINITY, tone: 'ok' },
        { from: 0, to: 100, tone: 'ok' },
      ]}
    />,
  );
  expect(gaugeHtml).not.toContain('NaN');

  let captured: EChartMod.EChartProps | undefined;
  const spy = vi.spyOn(EChartMod, 'EChart').mockImplementation(props => {
    captured = props;
    return <div data-mock-echart="" />;
  });
  try {
    await withUi(
      <TimelineWaterfallChart
        sourceKey="wf-nan"
        originMs={0}
        rows={[
          { key: 'bad', label: 'bad', startMs: Number.NaN, endMs: 100 },
          { key: 'ok', label: 'ok', startMs: 10, endMs: 2500 },
        ]}
        ariaLabel="Safe waterfall"
      />,
    );
    const xAxis = captured!.option.xAxis as { max: number };
    expect(Number.isFinite(xAxis.max)).toBe(true);
    expect(xAxis.max).toBe(2500);
  } finally {
    spy.mockRestore();
  }
});
