import type { EChartsCoreOption } from 'echarts/core';

export type { EChartsCoreOption, EChartsType } from 'echarts/core';

// Load in parallel, from the compiled series: a sparse line can be scatter and a gauge is a bar.
// The same renderer is used for interactive charts and the SVGs in exported reports.
export async function loadECharts(option: EChartsCoreOption) {
  const series = Array.isArray(option.series) ? option.series : [option.series];
  const types = new Set(series.map(s => s?.type));
  const [{ init }] = await Promise.all([
    import('./echartsRenderer'),
    (types.has('line') || types.has('scatter')) && import('./echartsTrend'),
    types.has('bar') && import('./echartsBar'),
    types.has('pie') && import('./echartsPie'),
    types.has('heatmap') && import('./echartsHeatmap'),
    types.has('sankey') && import('./echartsSankey'),
    option.tooltip && import('./echartsTooltip'),
    option.legend && import('./echartsLegend'),
    option.visualMap && types.has('line') && import('./echartsThreshold'),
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
