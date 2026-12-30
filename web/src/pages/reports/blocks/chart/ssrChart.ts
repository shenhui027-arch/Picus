import { brand } from '../../deckTemplates';
import type { OfficeChart } from '../../exportPlan';
import { officePreview } from '../../officePreview';
import { escapeXml } from '../../../../lib/format';
import { renderChartToSvgString } from '../../../../ui/chart/echartsCore';
import { getExportChartTheme } from '../../../../ui/chart/exportTheme';
import { SAMPLING_NOTE_HEIGHT } from '../../../../ui/chart/seriesSampling';
import { formatUnitLabel } from '../../format';
import { createReportTranslator } from '../../reportDoc';
import type { ChartBlockData, ResolvedBlock } from '../../types';
import {
  compileChartOption,
  NARROW_CHART_WIDTH,
  resolveLineSeriesVisuals,
  type ChartDegradedInfo,
  type LineSeriesVisual,
  type ChartCompileLabels,
} from '../../../../ui/chart/buildOption';
import { reportChartTheme, type ChartMode, type ReportChartTheme } from '../../../../ui/chart/reportChartTheme';

export interface PrerenderedChart {
  svg: string;
  width: number;
  height: number;
  visuals: LineSeriesVisual[];
  kind: string;
}

function dedupeVisualUnitLabels(
  visuals: LineSeriesVisual[],
  axisUnits?: [string, string],
): LineSeriesVisual[] {
  if (!axisUnits || visuals.length === 0) return visuals;
  const stripped = visuals.map(vis => {
    const unitTag = formatUnitLabel(vis.unit);
    if (!unitTag) return vis.name;
    const trimmed = vis.name.trim();
    for (const suffix of [`(${unitTag})`, `（${unitTag}）`]) {
      if (trimmed.endsWith(suffix)) {
        const base = trimmed.slice(0, -suffix.length).trim();
        if (base) return base;
      }
    }
    return vis.name;
  });
  // Only strip when resulting names remain unique (StaticSeriesLegend keys rows on vis.name).
  if (new Set(stripped).size === stripped.length) {
    return visuals.map((vis, idx) => ({ ...vis, name: stripped[idx] }));
  }
  return visuals;
}

function normalizeSvgViewport(svg: string, width: number, height: number, isSlide = false): string {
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
  const sizeDecl = isSlide
    ? 'display:block;width:100%;max-height:100%;'
    : 'display:block;width:100%;height:auto;';
  if (/\bstyle="[^"]*"/i.test(openTag)) {
    openTag = openTag.replace(/\bstyle="([^"]*)"/i, (_, existing: string) => {
      const cleaned = existing
        .replace(/(?:^|;)\s*(?:width|height)\s*:[^;]*/gi, '')
        .replace(/^[\s;]+|[\s;]+$/g, '');
      const prefix = cleaned ? `${cleaned};` : '';
      return `style="${prefix}${sizeDecl}"`;
    });
  } else {
    openTag += ` style="${sizeDecl}"`;
  }
  return openTag + stripped.slice(openEnd);
}

function renderDegradedSvg(degraded: ChartDegradedInfo, width: number, rt: ReportChartTheme): { svg: string; height: number } {
  const height = degraded.shape === 'flat' ? 56 : 48;
  const textColor = degraded.shape === 'empty' ? rt.colors.muted : rt.colors.text;
  const fontSize = Math.max(11, rt.fontSize.label);

  let spark = '';
  if (degraded.shape === 'flat' && degraded.points && degraded.points.length >= 2) {
    const pts = degraded.points.filter(
      (p): p is [number, number] => typeof p[0] === 'number' && typeof p[1] === 'number' && Number.isFinite(p[1]),
    );
    if (pts.length >= 2) {
      const sparkW = 120;
      const sparkH = 24;
      const x0 = Math.max(12, width - sparkW - 12);
      const y0 = Math.round((height - sparkH) / 2);
      const minT = pts[0][0];
      const maxT = pts[pts.length - 1][0];
      const spanT = Math.max(1, maxT - minT);
      const minV = degraded.minValue ?? Math.min(...pts.map(p => p[1]));
      const maxV = degraded.maxValue ?? Math.max(...pts.map(p => p[1]));
      const midV = (minV + maxV) / 2;
      const band = Math.max(Math.abs(midV) * 0.08, maxV - minV, 1e-6);
      const d = pts
        .map(([ts, v], i) => {
          const x = x0 + ((ts - minT) / spanT) * sparkW;
          const y = y0 + 3 + (1 - (v - (midV - band / 2)) / band) * (sparkH - 6);
          return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`;
        })
        .join(' ');
      spark = `<path d="${d}" fill="none" stroke="${escapeXml(degraded.color ?? rt.colors.categorical[0])}" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" />`;
    }
  }

  const dot =
    degraded.shape === 'zero'
      ? `<circle cx="14" cy="${Math.round(height / 2)}" r="4" fill="${escapeXml(degraded.color ?? rt.colors.categorical[0])}" />`
      : '';
  const textX = degraded.shape === 'zero' ? 26 : 10;

  const svg = [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}" preserveAspectRatio="xMidYMid meet" style="display:block;width:100%;height:auto;">`,
    dot,
    `<text x="${textX}" y="${Math.round(height / 2 + 4)}" fill="${escapeXml(textColor)}" font-family="${escapeXml(rt.fontFamily)}" font-size="${fontSize}">${escapeXml(degraded.headline)}</text>`,
    spark,
    `</svg>`,
  ].join('');

  return { svg, height };
}

/** Annotation texts drawn inside a static chart, in the report's own language. */
function staticChartLabels(language: string): ChartCompileLabels {
  const { tr } = createReportTranslator(language);
  return {
    threshold: tr('chart.threshold', { value: '{{value}}' }),
    incidentWindow: tr('chart.incidentWindow'),
    recovered: tr('table.values.recovered'),
    noData: tr('chart.noData'),
    eventsCount: count => tr('chart.eventsCount', { count }),
    onlySamples: count => tr('chart.onlySamples', { count }),
    allZero: (name, count) => (name ? tr('chart.allZero', { name, count }) : tr('chart.allZeroUnnamed', { count })),
    stableRange: (name, range) =>
      name ? tr('chart.stableRange', { name, range }) : tr('chart.stableRangeUnnamed', { range }),
    noSamplesInWindow: win => tr('chart.noSamplesInWindow', { window: win }),
    other: tr('chart.other'),
  };
}

/**
 * Renders a single ChartBlockData payload using ECharts SSR SVG renderer and report chart theme.
 * Dynamically imported so initial/gallery bundles never load ECharts.
 */
export async function renderSingleChartSvg(
  data: ChartBlockData,
  opts: {
    theme: 'light' | 'dark';
    mode?: ChartMode;
    width: number;
    height?: number;
    timezone?: string;
    compact?: boolean;
    embeddedLegend?: boolean;
    /** The report's language; annotations inside the chart are written in it. */
    language?: string;
    resolveSliceLabel: (key?: string, fallback?: string) => string;
  },
): Promise<PrerenderedChart | null> {
  const mode: ChartMode = opts.mode ?? (opts.theme === 'dark' ? 'screen-dark' : 'print-a4');
  const chartTheme = reportChartTheme(mode, undefined, opts.theme);
  const kind = data.kind ?? 'line';
  const isTimeSeries = kind === 'line' || kind === 'area';
  const visuals = isTimeSeries
    ? dedupeVisualUnitLabels(resolveLineSeriesVisuals(data, chartTheme, mode), data.axis_units)
    : [];
  const compiled = compileChartOption(data, chartTheme, {
    mode,
    timezone: opts.timezone,
    compact: opts.compact,
    narrow: opts.width < NARROW_CHART_WIDTH,
    width: opts.width,
    height: opts.height,
    resolveSliceLabel: opts.resolveSliceLabel,
    externalLegend: isTimeSeries && !opts.embeddedLegend,
    exportMode: true,
    showPeakMarker: true,
    labels: opts.language ? staticChartLabels(opts.language) : undefined,
  });
  if (!compiled) return null;

  const width = Math.max(240, Math.round(opts.width));
  if (
    compiled.degraded &&
    (compiled.degraded.shape === 'empty' || compiled.degraded.shape === 'zero' || compiled.degraded.shape === 'flat')
  ) {
    const degradedSvg = renderDegradedSvg(compiled.degraded, width, chartTheme);
    return {
      svg: degradedSvg.svg,
      width,
      height: degradedSvg.height,
      visuals: [],
      kind,
    };
  }

  const height = Math.max(96, Math.round(opts.height ?? compiled.height));
  // A deck has a separate, editable caption. Image-only exports need the note
  // inside the SVG, with its own row clear of the time axis and the legend.
  const notice = mode !== 'slide-16x9' && compiled.samplingNotice
    ? createReportTranslator(opts.language || 'en').tr('chart.coverage.' + compiled.samplingNotice) : '';
  const noteSize = Math.max(11, chartTheme.fontSize.label);
  const plotHeight = notice ? height - SAMPLING_NOTE_HEIGHT : height;
  const plot = await renderChartToSvgString(compiled.option, width, plotHeight);
  const rawSvg = notice ? [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">`,
    plot,
    `<text x="4" y="${height - 4}" fill="${escapeXml(chartTheme.colors.muted)}" font-family="${escapeXml(chartTheme.fontFamily)}" font-size="${noteSize}">${escapeXml(notice)}</text>`,
    '</svg>',
  ].join('') : plot;
  return {
    svg: normalizeSvgViewport(rawSvg, width, height, mode === 'slide-16x9'),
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
    mode?: ChartMode;
    timezone?: string;
    language?: string;
    resolveSliceLabel: (key?: string, fallback?: string) => string;
    sizeForBlock?: (block: ResolvedBlock) => { width: number; height?: number };
    extraCharts?: {
      key: string; block: ResolvedBlock; width: number; height?: number; compact?: boolean;
      chart?: OfficeChart; deckTheme?: 'light' | 'dark'; colors?: readonly string[];
    }[];
  },
): Promise<Map<string, PrerenderedChart>> {
  const map = new Map<string, PrerenderedChart>();
  const chartBlocks = blocks.filter(b => b.type === 'chart' && b.state !== 'missing' && b.data);
  const extras = (opts.extraCharts ?? []).filter(
    item => item.block.type === 'chart' && item.block.state !== 'missing' && item.block.data,
  );
  if (chartBlocks.length === 0 && extras.length === 0) return map;

  const tasks = [
    ...chartBlocks.map(block => {
      const size = opts.sizeForBlock?.(block) ?? { width: 880 };
      return { key: block.key, block, width: size.width, height: size.height, compact: undefined, chart: undefined };
    }),
    ...extras.map(item => ({ ...item, compact: item.compact ?? true })),
  ];

  const rendered = await Promise.all(
    tasks.map(async task => {
      if (task.chart && task.height) {
        const { chart, width, height, key } = task;
        const colors = task.colors ?? (task.deckTheme === 'dark'
          ? getExportChartTheme('dark').series.map(c => c.slice(1)) : brand.series);
        const svg = await officePreview(chart, width, height, colors, task.deckTheme).catch(() => '');
        return { key, res: svg ? { kind: chart.kind, svg, width, height, visuals: [] } : null };
      }
      const res = await renderSingleChartSvg(task.block.data as ChartBlockData, {
        theme: 'deckTheme' in task && task.deckTheme ? task.deckTheme : opts.theme,
        mode: opts.mode,
        width: task.width,
        height: task.height,
        compact: task.compact,
        timezone: opts.timezone,
        language: opts.language,
        resolveSliceLabel: opts.resolveSliceLabel,
        embeddedLegend: !!task.height && opts.mode === 'slide-16x9',
      }).catch(() => null);
      return { key: task.key, res };
    }),
  );

  for (const item of rendered) {
    if (item.res) map.set(item.key, item.res);
  }
  return map;
}
