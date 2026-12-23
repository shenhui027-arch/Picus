import type { EChartsCoreOption } from 'echarts/core';

export type { EChartsCoreOption, EChartsType } from 'echarts/core';

// The compiler can turn a gauge or a few pie slices into horizontal
// bars. Reveal the finished geometry along its own axis.
export function chartReveal(option: EChartsCoreOption) {
  const series = Array.isArray(option.series) ? option.series[0] : option.series;
  if (series?.type === 'pie') return 'radial';
  const x = Array.isArray(option.xAxis) ? option.xAxis[0] : option.xAxis;
  return series?.type === 'bar' && x?.type === 'category' ? 'vertical' : 'horizontal';
}

export function visualMapFlags(option: EChartsCoreOption) {
  const raw = option.visualMap;
  const list = Array.isArray(raw) ? raw : raw ? [raw] : [];
  let hasPiecewise = false;
  let hasContinuous = false;
  for (const item of list) {
    if (!item || typeof item !== 'object') continue;
    const type = (item as { type?: string }).type;
    if (type === 'piecewise') hasPiecewise = true;
    else hasContinuous = true;
  }
  return { hasPiecewise, hasContinuous };
}

// Load in parallel, from the compiled series: a sparse line can be scatter and a gauge is a bar.
// The same renderer is used for interactive charts and the SVGs in exported reports.
export async function loadECharts(option: EChartsCoreOption) {
  const series = Array.isArray(option.series) ? option.series : option.series ? [option.series] : [];
  const types = new Set(series.map(s => s?.type));
  const { hasPiecewise, hasContinuous } = visualMapFlags(option);
  const [{ init }] = await Promise.all([
    import('./echartsRenderer'),
    (types.has('line') || types.has('scatter')) && import('./echartsTrend'),
    types.has('bar') && import('./echartsBar'),
    types.has('pie') && import('./echartsPie'),
    types.has('heatmap') && import('./echartsHeatmap'),
    types.has('sankey') && import('./echartsSankey'),
    types.has('radar') && import('./echartsRadar'),
    (types.has('treemap') || types.has('sunburst')) && import('./echartsTreemap'),
    types.has('funnel') && import('./echartsFunnel'),
    option.tooltip && import('./echartsTooltip'),
    option.legend && import('./echartsLegend'),
    hasPiecewise && import('./echartsThreshold'),
    hasContinuous && import('./echartsVisualMapContinuous'),
    series.some(s => s?.markLine || s?.markArea || s?.markPoint) && import('./echartsMarks'),
  ]);
  return init;
}

/** Renders an ECharts option in headless SSR mode to a crisp standalone SVG string. */
export async function renderChartToSvgString(
  option: EChartsCoreOption,
  width: number,
  height: number,
): Promise<string> {
  const { tooltip: _tooltip, ...staticOption } = option;
  const initFn = await loadECharts(staticOption);
  const chart = initFn(null, undefined, {
    renderer: 'svg',
    ssr: true,
    width,
    height,
  });
  try {
    chart.setOption({ animation: false, ...staticOption }, { notMerge: true });
    return chart.renderToSVGString();
  } finally {
    chart.dispose();
  }
}
