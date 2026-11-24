import { renderChartToSvgString } from '../../../../ui/chart/echartsCore';
import { getExportChartTheme } from '../../../../ui/chart/exportTheme';
import type { ChartBlockData, ResolvedBlock } from '../../types';
import { compileChartOption, resolveLineSeriesVisuals, type LineSeriesVisual } from './buildOption';

export interface PrerenderedChart {
  svg: string;
  width: number;
  height: number;
  visuals: LineSeriesVisual[];
  kind: string;
}

function normalizeSvgViewport(svg: string, width: number, height: number): string {
  const stripped = svg.replace(/^\s*<\?xml[^>]*\?>\s*/i, '').trim();
  if (!stripped.startsWith('<svg')) return stripped;
  const openEnd = stripped.indexOf('>');
  if (openEnd < 0) return stripped;
  let openTag = stripped.slice(0, openEnd);
  if (!/\bviewBox=/i.test(openTag)) {
    openTag += ` viewBox="0 0 ${width} ${height}"`;
  }
  if (!/\bpreserveAspectRatio=/i.test(openTag)) {
    openTag += ' preserveAspectRatio="xMidYMid meet"';
  }
  if (/\bstyle="[^"]*"/i.test(openTag)) {
    openTag = openTag.replace(/\bstyle="([^"]*)"/i, (_, existing: string) => {
      return `style="${existing};display:block;width:100%;height:auto;"`;
    });
  } else {
    openTag += ' style="display:block;width:100%;height:auto;"';
  }
  return openTag + stripped.slice(openEnd);
}

/**
 * Renders a single ChartBlockData payload using ECharts SSR SVG renderer and export theme.
 * Dynamically imported so initial/gallery bundles never load ECharts.
 */
export async function renderSingleChartSvg(
  data: ChartBlockData,
  opts: {
    theme: 'light' | 'dark';
    width: number;
    height?: number;
    timezone?: string;
    compact?: boolean;
    resolveSliceLabel: (key?: string, fallback?: string) => string;
  },
): Promise<PrerenderedChart | null> {
  const chartTheme = getExportChartTheme(opts.theme);
  const kind = data.kind ?? 'line';
  const isTimeSeries = kind === 'line' || kind === 'area';
  const visuals = isTimeSeries ? resolveLineSeriesVisuals(data, chartTheme) : [];
  const compiled = compileChartOption(data, chartTheme, {
    timezone: opts.timezone,
    compact: opts.compact,
    resolveSliceLabel: opts.resolveSliceLabel,
    externalLegend: isTimeSeries,
    exportMode: true,
    showPeakMarker: true,
  });
  if (!compiled) return null;

  const width = Math.max(240, Math.round(opts.width));
  const height = Math.max(140, Math.round(opts.height ?? compiled.height));
  const rawSvg = await renderChartToSvgString(compiled.option, width, height, compiled.needsSankey);
  return {
    svg: normalizeSvgViewport(rawSvg, width, height),
    width,
    height,
    visuals,
    kind,
  };
}

/** Pre-renders every visible chart block in a snapshot in parallel for static HTML / print views. */
export async function prerenderSnapshotCharts(
  blocks: ResolvedBlock[],
  opts: {
    theme: 'light' | 'dark';
    timezone?: string;
    resolveSliceLabel: (key?: string, fallback?: string) => string;
    sizeForBlock?: (block: ResolvedBlock) => { width: number; height?: number };
  },
): Promise<Map<string, PrerenderedChart>> {
  const map = new Map<string, PrerenderedChart>();
  const chartBlocks = blocks.filter(b => b.type === 'chart' && b.state !== 'missing' && b.data);
  if (chartBlocks.length === 0) return map;

  const rendered = await Promise.all(
    chartBlocks.map(async block => {
      const size = opts.sizeForBlock?.(block) ?? { width: 880 };
      const res = await renderSingleChartSvg(block.data as ChartBlockData, {
        theme: opts.theme,
        width: size.width,
        height: size.height,
        timezone: opts.timezone,
        resolveSliceLabel: opts.resolveSliceLabel,
      });
      return { key: block.key, res };
    }),
  );

  for (const item of rendered) {
    if (item.res) map.set(item.key, item.res);
  }
  return map;
}
