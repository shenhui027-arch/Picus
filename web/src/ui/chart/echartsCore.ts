import { init, use, type EChartsCoreOption, type EChartsType } from 'echarts/core';
import {
  BarChart,
  GaugeChart,
  HeatmapChart,
  LineChart,
  PieChart,
  ScatterChart,
} from 'echarts/charts';
import {
  GridComponent,
  LegendComponent,
  MarkAreaComponent,
  MarkLineComponent,
  MarkPointComponent,
  TooltipComponent,
  VisualMapComponent,
} from 'echarts/components';
import { SVGRenderer } from 'echarts/renderers';

export type { EChartsCoreOption, EChartsType };

let corePromise: Promise<typeof init> | null = null;
let sankeyPromise: Promise<void> | null = null;

function ensureCore(): Promise<typeof init> {
  if (!corePromise) {
    corePromise = Promise.resolve().then(() => {
      use([
        SVGRenderer,
        LineChart,
        BarChart,
        PieChart,
        HeatmapChart,
        GaugeChart,
        ScatterChart,
        GridComponent,
        TooltipComponent,
        LegendComponent,
        MarkLineComponent,
        MarkAreaComponent,
        MarkPointComponent,
        VisualMapComponent,
      ]);
      return init;
    });
  }
  return corePromise;
}

function ensureSankey(): Promise<void> {
  if (!sankeyPromise) {
    sankeyPromise = import('./echartsSankey').then(({ SankeyChart }) => {
      use([SankeyChart]);
    });
  }
  return sankeyPromise;
}

export async function loadECharts(needsSankey = false): Promise<typeof init> {
  const initFn = await ensureCore();
  if (needsSankey) {
    await ensureSankey();
  }
  return initFn;
}

/** Renders an ECharts option in headless SSR mode to a crisp standalone SVG string. */
export async function renderChartToSvgString(
  option: EChartsCoreOption,
  width: number,
  height: number,
  needsSankey = false,
): Promise<string> {
  const initFn = await loadECharts(needsSankey);
  const chart = initFn(null, undefined, {
    renderer: 'svg',
    ssr: true,
    width,
    height,
  });
  try {
    chart.setOption({ animation: false, ...option }, { notMerge: true });
    return chart.renderToSVGString();
  } finally {
    chart.dispose();
  }
}
