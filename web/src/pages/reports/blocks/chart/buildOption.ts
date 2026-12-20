import { formatClock, formatDateTime, formatNumber, formatPercent } from '../../../../lib/format';
import type { EChartsCoreOption } from '../../../../ui/chart/echartsCore';
import type { ChartTheme } from '../../../../ui/chart/theme';
import { chartWindow, cleanSeriesLabel, formatMetricValue, formatScaledValue, formatUnitLabel } from '../../format';
import type { ChartBlockData, ChartKind, ChartSeries } from '../../types';
import {
  classifySeries,
  pickScale,
  reportChartTheme,
  type ChartMode,
  type ReportChartTheme,
  type SeriesShape,
  type ValueScale,
} from './reportChartTheme';

export interface ChartAnnotation {
  at: number;
  kind?: 'alert' | 'deploy' | 'restart' | 'recovered' | string;
  label?: string;
}

export interface ChartSeriesExt extends ChartSeries {
  step_ms?: number;
  role?: 'actual' | 'previous' | 'baseline' | 'forecast' | string;
}

export interface ChartBlockDataExt extends ChartBlockData {
  series?: ChartSeriesExt[];
}

export interface ChartDegradedInfo {
  shape: Exclude<SeriesShape, 'normal'>;
  headline: string;
  detail?: string;
  sampleCount: number;
  seriesName?: string;
  unit?: string;
  minValue?: number;
  maxValue?: number;
  lastValue?: number;
  points?: [number, number | null][];
  window?: [number, number];
  color?: string;
}

export interface CompiledChartOption {
  /** Resolve the painted mark after grouping, sorting, filtering and collapsing categories. */
  sourceRows?: (series: number, index: number, type?: string) => number[];
  timeCategories?: number[];
  option: EChartsCoreOption;
  height: number;
  summaryText: string;
  degraded?: ChartDegradedInfo;
  usesEndLabel?: boolean;
  resolvedUnit?: string;
}

export interface LineSeriesVisual {
  index: number;
  name: string;
  axis: 0 | 1;
  unit?: string;
  color: string;
  dash: 'solid' | 'dashed' | 'dotted';
  role?: string;
  lastValue: number | null;
  maxValue: number | null;
  maxAt: number | null;
  minValue: number | null;
  avgValue: number | null;
  medianValue: number | null;
  validCount: number;
  semantic?: string;
  polarity?: string;
}

export interface ChartCompileLabels {
  threshold?: string;
  incidentWindow?: string;
  recovered?: string;
  noData?: string;
  eventsCount?: (count: number) => string;
  onlySamples?: (count: number) => string;
  allZero?: (name: string | undefined, count: number) => string;
  stableRange?: (name: string | undefined, range: string) => string;
  noSamplesInWindow?: (windowText: string) => string;
  other?: string;
}

/** Below this container width a chart switches to its narrow tier. */
export const NARROW_CHART_WIDTH = 360;

export interface CompileChartOpts {
  selectedAt?: number;
  timezone?: string;
  compact?: boolean;
  /** The chart's container is under NARROW_CHART_WIDTH: thin the axes and let labels fit instead of rotating. */
  narrow?: boolean;
  /** Available chart box, in CSS pixels. Static exports may override the compiled height. */
  width?: number;
  height?: number;
  resolveSliceLabel: (key?: string, fallback?: string) => string;
  hiddenSeries?: ReadonlySet<string>;
  externalLegend?: boolean;
  exportMode?: boolean;
  showPeakMarker?: boolean;
  mode?: ChartMode;
  labels?: ChartCompileLabels;
}

/** Prevents ZRender rich-text style tag injection (`{style|text}`). */
function safeRichText(raw: string): string {
  return raw.replace(/\{([^}|]+)\|/g, '($1|');
}

/** Visual length of a label where CJK glyphs count as ~1.8 Latin characters. */
export function labelVisualLength(text: string): number {
  let len = 0;
  for (const ch of text) len += ch.charCodeAt(0) > 0x2e7f ? 1.8 : 1;
  return len;
}

/** True when all axis strings look like Unix epoch millisecond timestamps. */
export function isEpochMsValues(xs: readonly string[]): boolean {
  return (
    xs.length > 0 &&
    xs.every(raw => {
      const n = Number(raw);
      return Number.isFinite(n) && n >= 1e11 && n <= 1e14;
    })
  );
}

const bucketUnitScale: Record<string, number> = {
  us: 1e-3,
  µs: 1e-3,
  μs: 1e-3,
  ms: 1,
  s: 1e3,
  m: 60e3,
  min: 60e3,
  h: 3600e3,
  b: 1,
  kb: 1e3,
  kib: 1024,
  mb: 1e6,
  mib: 1024 ** 2,
  gb: 1e9,
  gib: 1024 ** 3,
  '%': 1,
};

/** Parses histogram/latency bucket labels (e.g. "20ms", "≤ 0.5", "1s+", "≤ +Inf") into numeric order. */
export function parseBucketOrder(raw: string): number | null {
  const cleaned = raw.replace(/^[\s≤<>=~]+/, '').trim();
  if (!cleaned) return null;
  if (/^\+?inf(?:inity)?$/i.test(cleaned)) return Infinity;
  const match = /^([+\-]?\d+(?:\.\d+)?)\s*(us|µs|μs|ms|s|min|m|h|b|kb|kib|mb|mib|gb|gib|%)?\+?$/i.exec(cleaned);
  if (!match) return null;
  const num = Number(match[1]);
  if (!Number.isFinite(num)) return null;
  const mult = match[2] ? (bucketUnitScale[match[2].toLowerCase()] ?? 1) : 1;
  return num * mult;
}

/** Sorts heatmap Y buckets ascending (lowest bucket at index 0 / bottom) when all labels parse numerically. */
export function sortHeatmapBuckets(raw: string[]): string[] {
  if (raw.length < 2) return raw;
  const parsed = raw.map(label => ({ label, order: parseBucketOrder(label) }));
  if (parsed.some(item => item.order === null)) return raw;
  return parsed.sort((a, b) => a.order! - b.order!).map(item => item.label);
}

/** True when a single-series bar chart represents a 0-100% capacity/waterline metric. */
export function isPercentWaterlineChart(
  data: ChartBlockData,
  unit: string,
  values: number[],
  stacked: boolean,
  seriesCount: number,
): boolean {
  if (stacked || seriesCount !== 1) return false;
  if (data.scale === 'percent_fixed' || data.palette === 'capacity') {
    return unit === '%' || unit === 'ratio' || data.scale === 'percent_fixed';
  }
  if (unit !== '%' && unit !== 'ratio') return false;
  const pcts = values.filter(Number.isFinite).map(v => (unit === 'ratio' ? v * 100 : v));
  return pcts.length > 0 && Math.min(...pcts) >= 0 && Math.max(...pcts) <= 100 && Math.max(...pcts) >= 25;
}

/** Middle-truncates long identifiers (hostnames, mount paths) while preserving both prefix and suffix. */
export function middleEllipsis(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  if (maxChars <= 3) return text.slice(0, maxChars);
  const keep = maxChars - 1;
  const head = Math.ceil(keep * 0.52);
  const tail = Math.floor(keep * 0.48);
  return `${text.slice(0, head)}…${text.slice(text.length - tail)}`;
}

function isReportChartTheme(theme: ChartTheme | ReportChartTheme): theme is ReportChartTheme {
  return 'mode' in theme && 'colors' in theme && 'line' in theme;
}

function resolveReportTheme(
  theme: ChartTheme | ReportChartTheme,
  mode?: ChartMode,
  exportMode = false,
): ReportChartTheme {
  if (isReportChartTheme(theme)) return theme;
  const isLight = theme.scheme === 'light';
  const inferredMode: ChartMode = mode ?? (exportMode ? (isLight ? 'print-a4' : 'screen-dark') : (isLight ? 'screen-light' : 'screen-dark'));
  return reportChartTheme(inferredMode);
}

function formatTimePoint(tsMs: number, timezone: string | undefined, spanMs: number, isFirstOnAxis = false): string {
  const iso = new Date(tsMs).toISOString();
  if (spanMs <= 5 * 60_000) {
    return formatClock(iso, timezone, false);
  }
  if (spanMs <= 24 * 3_600_000) {
    if (isFirstOnAxis && spanMs > 12 * 3_600_000) {
      return formatDateTime(iso, timezone, {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
      });
    }
    return formatDateTime(iso, timezone, {
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
  }
  if (spanMs <= 90 * 86_400_000) {
    return formatDateTime(iso, timezone, {
      month: '2-digit',
      day: '2-digit',
    });
  }
  return formatDateTime(iso, timezone, {
    year: 'numeric',
    month: '2-digit',
  });
}

function formatWindowSpan(startMs: number, endMs: number, timezone: string | undefined): string {
  const spanMs = Math.max(0, endMs - startMs);
  const sameDay =
    formatDateTime(startMs, timezone, { year: 'numeric', month: '2-digit', day: '2-digit' }) ===
    formatDateTime(endMs, timezone, { year: 'numeric', month: '2-digit', day: '2-digit' });
  const startFmt = formatDateTime(startMs, timezone, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });
  const endFmt = formatDateTime(endMs, timezone, sameDay && spanMs < 86_400_000
    ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
    : { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  return `${startFmt}–${endFmt}`;
}

function baseTooltip(rt: ReportChartTheme): Record<string, unknown> {
  return {
    renderMode: 'richText',
    confine: true,
    backgroundColor: rt.colors.tooltipBg,
    borderColor: rt.colors.axis,
    borderWidth: 1,
    padding: [8, 10],
    textStyle: {
      color: rt.colors.tooltipText,
      fontFamily: rt.fontFamily,
      fontSize: 12,
    },
  };
}

function resolveThreshold(data: ChartBlockData): number | null {
  if (data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number') {
    return data.threshold.value;
  }
  return null;
}

/** Validates an optional Grafana Explore link on chart data before rendering it as an anchor. */
export function safeExploreUrl(raw?: string): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) return trimmed;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? trimmed : null;
  } catch {
    return null;
  }
}

const valueAxisInterval = (unit?: string) => (unit?.trim() === 'count' ? 1 : undefined);

/** Infers the sampling step from positive median timestamp deltas across series points. */
export function inferStepMs(points: [number, number | null][]): number {
  const deltas: number[] = [];
  for (let i = 1; i < points.length; i += 1) {
    const dt = points[i][0] - points[i - 1][0];
    if (dt > 0 && Number.isFinite(dt)) deltas.push(dt);
  }
  if (deltas.length === 0) return 0;
  deltas.sort((a, b) => a - b);
  return deltas[Math.floor(deltas.length / 2)];
}

/** Inserts explicit `null` gap markers when consecutive valid samples exceed `1.5 * stepMs` so lines break instead of bridging gaps. */
export function insertGapNulls(points: [number, number | null][], stepMs: number): [number, number | null][] {
  if (points.length <= 1 || stepMs <= 0) {
    return points.map(([ts, v]) => [ts, v]);
  }
  const sorted = [...points].sort((a, b) => a[0] - b[0]);
  const out: [number, number | null][] = [];
  const gapLimit = stepMs * 1.5;
  for (let i = 0; i < sorted.length; i += 1) {
    const [ts, val] = sorted[i];
    if (i > 0) {
      const prevTs = sorted[i - 1][0];
      const prevVal = sorted[i - 1][1];
      if (prevVal !== null && val !== null && ts - prevTs > gapLimit) {
        out.push([prevTs + Math.min(stepMs, Math.floor((ts - prevTs) / 2)), null]);
      }
    }
    out.push([ts, val]);
  }
  return out;
}

/** Resolves the intended query window [start, end] in ms from chart metadata or point timestamps. */
export function resolveQueryWindow(data: ChartBlockDataExt, pointMin: number, pointMax: number): [number, number] {
  const window = chartWindow(data.window);
  if (window) return window;
  const queriedRanges = (data.series ?? [])
    .map(s => s.coverage?.queried)
    .filter((q): q is [number, number] => Array.isArray(q) && q.length === 2 && q[1] > q[0]);
  if (queriedRanges.length > 0) {
    return [
      Math.min(...queriedRanges.map(q => q[0])),
      Math.max(...queriedRanges.map(q => q[1])),
    ];
  }
  if (
    data.coverage?.observed &&
    data.coverage.observed.length === 2 &&
    data.coverage.observed[1] > data.coverage.observed[0]
  ) {
    return [
      Math.min(data.coverage.observed[0], pointMin),
      Math.max(data.coverage.observed[1], pointMax),
    ];
  }
  return [pointMin, pointMax];
}

function computeMedian(sortedAsc: number[]): number | null {
  if (sortedAsc.length === 0) return null;
  const mid = Math.floor(sortedAsc.length / 2);
  if (sortedAsc.length % 2 === 1) return sortedAsc[mid];
  return (sortedAsc[mid - 1] + sortedAsc[mid]) / 2;
}

function computeNiceAxisMin(
  values: number[],
  unit: string | undefined,
  isPercentFixed: boolean,
): number | undefined {
  if (isPercentFixed || unit === 'ratio' || unit === '%') return 0;
  if (values.length === 0) return 0;
  const nonNeg = values.every(v => v >= 0);
  if (!nonNeg) return undefined;
  const minV = Math.min(...values);
  const maxV = Math.max(...values);
  if (maxV <= 0 || minV < maxV * 0.4) return 0;
  const span = Math.max(1e-9, maxV - minV);
  const pad = span * 0.15;
  return Math.max(0, minV - pad);
}

export function resolveBarSemanticColor(semantic: string | undefined, rt: ReportChartTheme): string | null {
  switch (semantic) {
    case 'error':
    case 'bad':
      return rt.colors.bad;
    case 'warn':
    case 'warning':
      return rt.colors.warn;
    case 'ok':
      return rt.colors.ok;
    default:
      return null;
  }
}

/** Computes consistent colors (C1–C5 + neutral, no red/green/amber), line styles, axis assignments, stats, and cleaned names. */
export function resolveLineSeriesVisuals(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  mode?: ChartMode,
): LineSeriesVisual[] {
  const rt = resolveReportTheme(theme, mode);
  const ext = data as ChartBlockDataExt;
  const series = ext.series ?? [];
  const unit = data.unit || series[0]?.unit;
  const axisUnits = data.axis_units;
  const usedNames = new Map<string, number>();
  let catCursor = 0;

  return series.map((s, idx) => {
    const sUnit = s.unit || unit;
    const axis: 0 | 1 = axisUnits && s.axis === 1 ? 1 : 0;
    const role = s.role;
    const isContext = role === 'previous' || role === 'baseline';
    const color = isContext
      ? rt.colors.neutral
      : rt.colors.categorical[catCursor++ % rt.colors.categorical.length];
    const dash: 'solid' | 'dashed' | 'dotted' = isContext
      ? 'dashed'
      : role === 'forecast'
        ? 'dotted'
        : 'solid';

    let name = cleanSeriesLabel(s.label, s.labels, sUnit, idx);
    const count = usedNames.get(name) ?? 0;
    usedNames.set(name, count + 1);
    if (count > 0) name = `${name} #${count + 1}`;

    let lastValue: number | null = null;
    let maxValue: number | null = null;
    let maxAt: number | null = null;
    let minValue: number | null = null;
    let sum = 0;
    const validVals: number[] = [];
    for (let i = 0; i < s.points.length; i += 1) {
      const pt = s.points[i];
      const ts = pt?.[0];
      const v = pt?.[1];
      if (typeof v === 'number' && Number.isFinite(v)) {
        lastValue = v;
        validVals.push(v);
        if (maxValue === null || v > maxValue) {
          maxValue = v;
          maxAt = typeof ts === 'number' ? ts : null;
        }
        if (minValue === null || v < minValue) {
          minValue = v;
        }
        sum += v;
      }
    }
    const validCount = validVals.length;
    const avgValue = validCount > 0 ? sum / validCount : null;
    validVals.sort((a, b) => a - b);
    const medianValue = computeMedian(validVals);

    return {
      index: idx,
      name,
      axis,
      unit: sUnit,
      color,
      dash,
      role,
      lastValue,
      maxValue,
      maxAt,
      minValue,
      avgValue,
      medianValue,
      validCount,
      semantic: s.semantic,
      polarity: s.polarity,
    };
  });
}

function resolveThresholdLabel(valueStr: string, labels?: ChartCompileLabels): string {
  if (labels?.threshold) return labels.threshold.replace('{{value}}', valueStr).trim();
  return `Threshold ${valueStr}`;
}

function buildClusteredEventMarkLines(
  annotations: ChartAnnotation[],
  spanMs: number,
  rt: ReportChartTheme,
  plotWidth: number,
  winStart: number,
  labels?: ChartCompileLabels,
): Record<string, unknown>[] {
  const sorted = annotations.filter(a => a.at >= winStart && a.at <= winStart + spanMs).sort((a, b) => a.at - b.at);
  // Reserve an independent event rail above the incident window and the peak. Group labels by
  // their projected pixel footprint, keeping original event times in the linked timeline.
  const marker = (anchor: ChartAnnotation, count: number) => {
    const name = anchor.label || anchor.kind || '';
    const rawText = count > 1 ? (labels?.eventsCount?.(count) ?? `${count} events`)
      : name === 'recovered' ? labels?.recovered ?? name : name;
    const text = labelVisualLength(rawText) > 22 ? middleEllipsis(rawText, 16) : rawText;
    const x = spanMs > 0 ? (anchor.at - winStart) / spanMs * plotWidth : plotWidth / 2;
    const width = Math.ceil(labelVisualLength(text) * rt.fontSize.annotation * 0.62) + 8;
    const align = x > plotWidth - width / 2 ? 'right' : x < width / 2 ? 'left' : 'center';
    const left = x - (align === 'left' ? 0 : align === 'right' ? width : width / 2);
    return { anchor, count, text, align, left, right: left + width };
  };
  const groups: ReturnType<typeof marker>[] = [];
  for (const event of sorted) {
    let next = marker(event, 1);
    while (groups.length && groups[groups.length - 1].right >= next.left) {
      const prior = groups.pop()!;
      next = marker(prior.anchor, prior.count + next.count);
    }
    groups.push(next);
  }
  return groups.map(({ anchor, text, align }) => {
    return {
      xAxis: anchor.at,
      lineStyle: { color: rt.colors.muted, width: 1, type: 'solid' as const },
      label: {
        show: Boolean(text),
        rotate: 0,
        position: 'end' as const,
        align,
        distance: rt.fontSize.annotation + 12,
        formatter: () => safeRichText(text),
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.annotation,
      },
    };
  });
}

function buildLineOrAreaOption(
  rawData: ChartBlockData,
  filled: boolean,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const data = rawData as ChartBlockDataExt;
  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const { timezone, compact, narrow, hiddenSeries, externalLegend, showPeakMarker = true, labels } = opts;

  const series = data.series ?? [];
  const visuals = resolveLineSeriesVisuals(data, rt, rt.mode);
  const timestamps: number[] = [];
  const validValues: number[] = [];

  series.forEach(s => {
    for (const [ts, v] of s.points) {
      if (Number.isFinite(ts)) timestamps.push(ts);
      if (v !== null && Number.isFinite(v)) validValues.push(v);
    }
  });

  // Handle completely empty observation window gracefully (§3.6 special data: empty)
  if (series.length === 0 || validValues.length === 0 || timestamps.length === 0) {
    const window = chartWindow(data.window);
    const winText = window ? formatWindowSpan(window[0], window[1], timezone) : '';
    const headline = winText
      ? (labels?.noSamplesInWindow ? labels.noSamplesInWindow(winText) : `No samples in ${winText}`)
      : (labels?.noData ?? 'No observation data');
    return {
      height: 48,
      summaryText: '0 samples',
      option: {},
      degraded: {
        shape: 'empty',
        headline,
        sampleCount: 0,
        window,
      },
    };
  }

  const pointMinT = Math.min(...timestamps);
  const pointMaxT = Math.max(...timestamps);
  const [winStart, winEnd] = resolveQueryWindow(data, pointMinT, pointMaxT);
  const spanMs = Math.max(1, winEnd - winStart);
  const unit = data.unit || series[0]?.unit;
  const thresholdVal = resolveThreshold(data);

  const seriesSteps = series.map(s => (s.step_ms && s.step_ms > 0 ? s.step_ms : inferStepMs(s.points)));
  const seriesShapes = series.map((s, idx) => classifySeries(s.points, spanMs, seriesSteps[idx]));

  const hasAxis0 = visuals.some(v => v.axis === 0);
  const hasAxis1 = Boolean(data.axis_units && visuals.some(v => v.axis === 1));
  const panelAxes: (0 | 1)[] = hasAxis0 && hasAxis1 ? [0, 1] : [hasAxis1 && !hasAxis0 ? 1 : 0];
  const isSinglePanel = panelAxes.length === 1;

  // Single-panel degraded checks: zero & flat replace the big coordinate system (§3.6)
  if (isSinglePanel && opts.selectedAt === undefined) {
    const primaryName = series.length === 1 ? visuals[0]?.name : undefined;
    const totalSamples = visuals.reduce((acc, v) => acc + v.validCount, 0);
    const primaryUnit = visuals[0]?.unit || unit;

    if (seriesShapes.every(sh => sh === 'zero')) {
      const headline = labels?.allZero
        ? labels.allZero(primaryName, totalSamples)
        : primaryName
          ? `${primaryName} stayed at 0 (${totalSamples} samples)`
          : `Stayed at 0 (${totalSamples} samples)`;
      return {
        height: 48,
        summaryText: `${series.length} series, all zero (${totalSamples} samples)`,
        option: {},
        degraded: {
          shape: 'zero',
          headline,
          sampleCount: totalSamples,
          seriesName: primaryName,
          unit: primaryUnit,
          lastValue: 0,
          minValue: 0,
          maxValue: 0,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        },
      };
    }

    const thresholdCrossed =
      thresholdVal !== null && validValues.some(v => v > thresholdVal);
    if (!thresholdCrossed && seriesShapes.every(sh => sh === 'flat')) {
      const minV = Math.min(...validValues);
      const maxV = Math.max(...validValues);
      const scale = pickScale(validValues, primaryUnit ?? '');
      const rangeStr = `${formatScaledValue(minV, scale, false)}~${formatScaledValue(maxV, scale, true)}`;
      const headline = labels?.stableRange
        ? labels.stableRange(primaryName, rangeStr)
        : primaryName
          ? `${primaryName} steady at ${rangeStr}`
          : `Steady at ${rangeStr}`;
      return {
        height: 56,
        summaryText: `${series.length} series, flat ${rangeStr}`,
        option: {},
        degraded: {
          shape: 'flat',
          headline,
          sampleCount: totalSamples,
          seriesName: primaryName,
          unit: primaryUnit,
          minValue: minV,
          maxValue: maxV,
          lastValue: visuals[0]?.lastValue ?? undefined,
          points: series[0]?.points,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        },
      };
    }
  }

  const allSparseSingle = isSinglePanel && seriesShapes.every(sh => sh === 'sparse');
  const scaleByAxis = new Map<0 | 1, ValueScale>();
  const bounds = new Map<0 | 1, { min?: number; max?: number; span: number }>();
  for (const axisId of panelAxes) {
    const axisVals: number[] = [];
    series.forEach((s, idx) => {
      if ((visuals[idx]?.axis ?? 0) !== axisId) return;
      for (const [, v] of s.points) {
        if (v !== null && Number.isFinite(v)) axisVals.push(v);
      }
    });
    if (axisId === 0 && thresholdVal !== null) axisVals.push(thresholdVal);
    const axisUnit = data.axis_units ? data.axis_units[axisId] : (visuals.find(v => v.axis === axisId)?.unit || unit || '');
    scaleByAxis.set(axisId, pickScale(axisVals, axisUnit ?? ''));
    const fixed = data.scale === 'percent_fixed';
    const allZero = axisVals.length > 0 && axisVals.every(v => v === 0);
    const min = computeNiceAxisMin(axisVals, axisUnit, fixed);
    const max = fixed ? (axisUnit === 'ratio' ? 1 : 100)
      : allZero && (axisUnit === 'ratio' || axisUnit === '%') ? (axisUnit === 'ratio' ? 0.01 : 1) : undefined;
    // Auto axes can grow to the next tick. Allow one extra interval when estimating label separation.
    const span = (max ?? Math.max(0, ...axisVals)) - (min ?? Math.min(0, ...axisVals));
    bounds.set(axisId, { min, max, span: max === undefined ? span * (1 + 1 / rt.axis.tickCount) : span });
  }

  const primaryScale = scaleByAxis.get(panelAxes[0])!;
  const baseHeight = isSinglePanel ? (compact ? 200 : 236) : (compact ? 260 : 300);
  const hasEvents = data.annotations?.length || (data.highlight?.start != null && data.highlight.end == null);
  const topPad = hasEvents ? 2 * rt.fontSize.annotation + 20 : 28;
  const axisPad = 24;
  const panelGap = 36;
  const topFraction = 0.44;
  const plotHeight = (opts.height ?? baseHeight) - topPad - axisPad - rt.fontSize.tick - 12;
  const canLabel = !narrow && !allSparseSingle && rt.line.endLabel && series.length <= 4;
  const labelTexts = canLabel ? visuals.map(v => {
    const name = middleEllipsis(v.name, 14);
    const scale = scaleByAxis.get(v.axis) ?? primaryScale;
    return v.lastValue === null ? name : `${name} ${formatScaledValue(v.lastValue, scale, true)}`;
  }) : [];
  const gutter = Math.max(isSlide ? 140 : 112, ...labelTexts.map(text => Math.ceil(labelVisualLength(text) * rt.fontSize.label * 0.6) + 14));
  // A legend keeps the names and values accessible when adjacent endpoints cannot fit one text row.
  // Check all series, including hidden ones, so toggling the legend never removes it.
  const useEndLabel = canLabel && gutter <= 220 && (!opts.width || opts.width - gutter >= NARROW_CHART_WIDTH - rt.grid.right)
    && panelAxes.every(axis => {
      const values = visuals.filter(v => v.axis === axis).map(v => v.lastValue);
      if (values.length < 2) return true;
      const sorted = values.filter(v => v !== null).sort((a, b) => a - b);
      if (sorted.length !== values.length) return false;
      const height = isSinglePanel ? plotHeight : (plotHeight - panelGap) * topFraction;
      const span = bounds.get(axis)!.span;
      return span > 0 && sorted.every((value, i) => !i || (value - sorted[i - 1]) * height >= span * (rt.fontSize.label + 4));
    });
  const showBottomLegend = !allSparseSingle && !useEndLabel && !externalLegend && series.length > 1;
  const selected: Record<string, boolean> = {};
  if (hiddenSeries && hiddenSeries.size > 0) {
    for (const v of visuals) {
      selected[v.name] = !hiddenSeries.has(v.name);
    }
  }

  // Peak marker eligibility: only when peak >= 1.5 * median and series is normal
  const peakSeriesIndexByAxis = new Map<0 | 1, number>();
  if (showPeakMarker && !allSparseSingle) {
    for (const axisId of panelAxes) {
      let bestIdx = -1;
      let bestVal = -Infinity;
      visuals.forEach((v, idx) => {
        if (v.axis !== axisId) return;
        if (seriesShapes[idx] !== 'normal') return;
        if (v.maxValue === null || v.maxAt === null || v.maxValue <= 0) return;
        if (v.minValue !== null && v.maxValue <= v.minValue) return;
        const median = v.medianValue ?? 0;
        if (median > 0 && v.maxValue < median * 1.5) return;
        if (v.maxValue > bestVal) {
          bestVal = v.maxValue;
          bestIdx = idx;
        }
      });
      if (bestIdx >= 0) peakSeriesIndexByAxis.set(axisId, bestIdx);
    }
  }

  const hlStart = typeof data.highlight?.start === 'number' ? data.highlight.start : null;
  const hlEnd = typeof data.highlight?.end === 'number' ? data.highlight.end : null;
  const annotations = (data.annotations ?? []).map(event => ({
    ...event, at: typeof event.at === 'string' ? Date.parse(event.at) : event.at,
  }));
  if (hlStart !== null && hlEnd === null) {
    annotations.push({ at: hlStart, kind: 'alert', label: data.highlight?.text });
  }
  const rightPad = useEndLabel ? gutter : rt.grid.right;
  const plotWidth = Math.max(80, (opts.width || (narrow ? 300 : 480)) - rightPad - 64);
  const eventMarkLines = buildClusteredEventMarkLines(annotations, spanMs, rt, plotWidth, winStart, labels);
  if (!isStatic && opts.selectedAt !== undefined && opts.selectedAt >= winStart && opts.selectedAt <= winEnd) {
    eventMarkLines.push({
      xAxis: opts.selectedAt, lineStyle: { color: rt.colors.text, width: 1.5, type: 'dashed' }, label: { show: false },
    });
  }

  const coverageAreas: [Record<string, unknown>, Record<string, unknown>][] = [];
  if (pointMinT - winStart > spanMs * 0.15) {
    coverageAreas.push([
      { xAxis: winStart, name: labels?.noData ?? 'No data' },
      { xAxis: pointMinT },
    ]);
  }
  if (winEnd - pointMaxT > spanMs * 0.15) {
    coverageAreas.push([
      { xAxis: pointMaxT, name: labels?.noData ?? 'No data' },
      { xAxis: winEnd },
    ]);
  }

  const totalHeight = baseHeight + (showBottomLegend ? 28 : 0);
  const grids = isSinglePanel
    ? [
        {
          top: topPad,
          right: rightPad,
          bottom: showBottomLegend ? 50 : axisPad,
          left: isSlide ? 12 : rt.grid.left,
          outerBoundsMode: 'same',
          outerBoundsContain: 'axisLabel',
        },
      ]
    : (() => {
        const bottomPad = showBottomLegend ? 54 : rt.grid.bottom;
        const availH = Math.max(120, totalHeight - topPad - bottomPad - panelGap);
        const h0 = Math.round(availH * topFraction);
        const h1 = availH - h0;
        const fixedLeft = isSlide ? 62 : 56;
        return [
          { top: topPad, height: h0, left: fixedLeft, right: rightPad },
          { top: topPad + h0 + panelGap, height: h1, left: fixedLeft, right: rightPad },
        ];
      })();

  const indexed = data.time_x === false;
  const xAxes = panelAxes.map((_, pIdx) => {
    const isBottom = pIdx === panelAxes.length - 1;
    return {
      type: indexed ? 'value' as const : 'time' as const,
      gridIndex: pIdx,
      min: winStart,
      max: winEnd,
      boundaryGap: false,
      splitNumber: narrow ? 3 : isSlide ? 5 : 6,
      minInterval: indexed ? 1 : spanMs > 5 * 60_000 && spanMs <= 24 * 3_600_000 ? 60_000 : undefined,
      axisLine: { show: true, lineStyle: { color: rt.colors.axis, width: isSlide ? 1.5 : 1 } },
      axisTick: { show: isBottom, length: isSlide ? 6 : 4, lineStyle: { color: rt.colors.axis } },
      splitLine: { show: false },
      axisLabel: {
        show: isBottom,
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        hideOverlap: true,
        formatter: (val: number, index?: number) =>
          indexed ? String(val + 1) : safeRichText(formatTimePoint(val, timezone, spanMs, index === 0)),
      },
    };
  });

  const yAxes = panelAxes.map((axisId, pIdx) => {
    const scale = scaleByAxis.get(axisId)!;
    const axisUnit = data.axis_units ? data.axis_units[axisId] : (visuals.find(v => v.axis === axisId)?.unit || unit);
    const { min, max } = bounds.get(axisId)!;

    return {
      type: 'value' as const,
      gridIndex: pIdx,
      min,
      max,
      name: scale.unit || undefined,
      nameLocation: 'end' as const,
      nameGap: 10,
      nameTextStyle: {
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        align: 'left' as const,
      },
      splitNumber: narrow ? 3 : rt.axis.tickCount,
      // Never request finer ticks than the axis labels can distinguish (e.g. up = 0/1).
      minInterval: Math.max(valueAxisInterval(axisUnit) ?? 0, scale.divisor / 10 ** scale.digits),
      axisLine: { show: false },
      axisTick: { show: false },
      splitLine: {
        show: rt.axis.showSplitLines === 'y',
        lineStyle: {
          color: rt.colors.grid,
          type: 'solid' as const,
          width: rt.mode === 'print-a4' ? 0.67 : 1,
        },
      },
      axisLabel: {
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        formatter: (val: number) => safeRichText(formatScaledValue(val, scale, false)),
      },
    };
  });

  const visualMaps: Record<string, unknown>[] = [];
  const echartsSeries = series.map((s, idx) => {
    const vis = visuals[idx];
    const panelIdx = panelAxes.indexOf(vis.axis);
    const safePanelIdx = panelIdx >= 0 ? panelIdx : 0;
    const scale = scaleByAxis.get(vis.axis) ?? primaryScale;
    const shape = seriesShapes[idx];
    const isSparse = shape === 'sparse';
    const isFirstOnPanel = series.findIndex((_, i) => visuals[i].axis === vis.axis) === idx;
    const isPrimaryChartSeries = idx === 0;

    // Only turn over-threshold segments red on axis 0
    const hasOverThreshold =
      vis.axis === 0 &&
      thresholdVal !== null &&
      s.points.some(([, v]) => typeof v === 'number' && Number.isFinite(v) && v > thresholdVal);
    const useThresholdVisualMap = hasOverThreshold && thresholdVal !== null && !isSparse;
    if (useThresholdVisualMap && thresholdVal !== null) {
      const hiRaw = Math.max(vis.maxValue ?? thresholdVal, thresholdVal);
      const loRaw = Math.min(vis.minValue ?? thresholdVal, thresholdVal);
      const spanPad = Math.max(1e-6, (hiRaw - loRaw) * 0.05, Math.abs(thresholdVal) * 0.05);
      visualMaps.push({
        show: false,
        type: 'piecewise',
        dimension: 1,
        seriesIndex: idx,
        outOfRange: { color: vis.color },
        // Both pieces are closed finite intervals: ECharts builds the line gradient from finite
        // piece edges and throws when every piece is open-ended (#496).
        pieces: [
          { gte: loRaw - spanPad, lte: thresholdVal, color: vis.color },
          { gt: thresholdVal, lte: hiRaw + spanPad, color: rt.colors.bad },
        ],
      });
    }

    const markLineData: Record<string, unknown>[] = [];
    if (isPrimaryChartSeries && thresholdVal !== null) {
      const thrColor = rt.colors.warn;
      markLineData.push({
        yAxis: thresholdVal,
        lineStyle: { color: thrColor, type: [4, 3], width: isSlide ? 1.5 : 1 },
        label: {
          show: true,
          formatter: () => safeRichText(resolveThresholdLabel(formatScaledValue(thresholdVal, scale, true), labels)),
          color: thrColor,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.annotation,
          position: 'insideEndTop' as const,
        },
      });
    }
    if (isFirstOnPanel && eventMarkLines.length > 0) {
      markLineData.push(...(isPrimaryChartSeries ? eventMarkLines : eventMarkLines.map(line => ({ ...line, label: { show: false } }))));
    }
    const markLine = markLineData.length > 0 ? { silent: true, symbol: 'none', data: markLineData } : undefined;

    const markAreaData: [Record<string, unknown>, Record<string, unknown>][] = [];
    if (isFirstOnPanel && hlStart !== null && hlEnd !== null) {
      const hlMidRatio = spanMs > 0 ? ((hlStart + hlEnd) / 2 - winStart) / spanMs : 0.5;
      const hlAlign: 'left' | 'center' | 'right' = hlMidRatio > 0.78 ? 'right' : hlMidRatio < 0.22 ? 'left' : 'center';
      markAreaData.push([
        {
          xAxis: hlStart,
          name: labels?.incidentWindow ?? 'Incident',
          itemStyle: { color: rt.colors.bad, opacity: isSlide ? 0.08 : 0.06, borderWidth: 0 },
          label: {
            show: isPrimaryChartSeries,
            position: 'top' as const,
            distance: 4,
            align: hlAlign,
            color: rt.colors.bad,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
          },
        },
        { xAxis: hlEnd },
      ]);
    }
    if (isFirstOnPanel && coverageAreas.length > 0) {
      for (const [startArea, endArea] of coverageAreas) {
        markAreaData.push([
          {
            ...startArea,
            itemStyle: { color: rt.colors.neutral, opacity: 0.05, borderWidth: 0 },
            label: {
              show: isPrimaryChartSeries,
              position: 'inside' as const,
              color: rt.colors.muted,
              fontFamily: rt.fontFamily,
              fontSize: rt.fontSize.annotation,
            },
          },
          endArea,
        ]);
      }
    }
    const markArea = markAreaData.length > 0 ? { silent: true, data: markAreaData } : undefined;

    const showPeak = peakSeriesIndexByAxis.get(vis.axis) === idx && vis.maxValue !== null && vis.maxAt !== null;
    const peakOverThreshold =
      showPeak && vis.axis === 0 && thresholdVal !== null && vis.maxValue !== null && vis.maxValue > thresholdVal;
    const peakColor = peakOverThreshold ? rt.colors.bad : vis.color;
    const peakRatio = showPeak && spanMs > 0 ? (vis.maxAt! - winStart) / spanMs : 0.5;
    const peakAlign: 'left' | 'center' | 'right' =
      peakRatio < 0.18 ? 'left' : peakRatio > 0.82 ? 'right' : 'center';
    // A peak at the top tick would otherwise paint directly over the incident caption.
    const axis = bounds.get(vis.axis)!;
    const peakBelow = hlStart !== null && hlEnd !== null && vis.maxValue !== null
      && vis.maxValue - (axis.min ?? 0) > axis.span * 0.5;
    const markPoint = showPeak
      ? {
          silent: true,
          symbol: 'circle',
          symbolSize: 6,
          itemStyle: { color: peakColor },
          label: {
            show: true,
            position: peakBelow ? 'bottom' : 'top',
            align: peakAlign,
            distance: 5,
            formatter: () => safeRichText(formatScaledValue(vis.maxValue!, scale, true)),
            color: peakColor,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
            fontWeight: 600,
          },
          data: [{ coord: [vis.maxAt!, vis.maxValue!] }],
        }
      : undefined;

    if (isSparse) {
      const validPts = s.points
        .filter((pt): pt is [number, number] => typeof pt[1] === 'number' && Number.isFinite(pt[1]))
        .map(([ts, v]) =>
          vis.axis === 0 && thresholdVal !== null && v > thresholdVal
            ? { value: [ts, v], itemStyle: { color: rt.colors.bad } }
            : [ts, v],
        );
      return {
        name: vis.name,
        type: 'scatter' as const,
        xAxisIndex: safePanelIdx,
        yAxisIndex: safePanelIdx,
        symbol: 'circle',
        symbolSize: isSlide ? 8 : 7,
        itemStyle: { color: vis.color },
        label: {
          show: true,
          position: 'top' as const,
          distance: 5,
          color: rt.colors.text,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.annotation,
          formatter: (raw: unknown) => {
            const entry = raw as { value?: [number, number] };
            const val = entry.value?.[1];
            return typeof val === 'number' ? safeRichText(formatScaledValue(val, scale, true)) : '';
          },
        },
        markLine,
        markArea,
        data: validPts,
      };
    }

    const gapBrokenPoints = insertGapNulls(s.points, seriesSteps[idx]);
    return {
      name: vis.name,
      type: 'line' as const,
      xAxisIndex: safePanelIdx,
      yAxisIndex: safePanelIdx,
      showSymbol: vis.validCount <= 12,
      symbol: 'circle',
      symbolSize: isSlide ? 6 : 4,
      smooth: false,
      connectNulls: false,
      // Omit explicit lineStyle/itemStyle/areaStyle colors when visualMap is active so ECharts
      // applies the piecewise threshold gradient instead of overriding it with the series color.
      lineStyle: useThresholdVisualMap
        ? { width: rt.line.width, type: vis.dash }
        : {
            width: rt.line.width,
            color: vis.color,
            type: vis.dash,
          },
      itemStyle: useThresholdVisualMap ? undefined : { color: vis.color },
      areaStyle: filled
        ? useThresholdVisualMap
          ? { opacity: rt.line.areaOpacity }
          : { color: vis.color, opacity: rt.line.areaOpacity }
        : undefined,
      endLabel: useEndLabel
        ? {
            show: true,
            distance: 6,
            color: vis.color,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
            formatter: () => safeRichText(labelTexts[idx]),
          }
        : undefined,
      labelLayout: useEndLabel ? { moveOverlap: 'shiftY' as const } : undefined,
      emphasis: { focus: 'series' as const },
      markLine,
      markArea,
      markPoint,
      data: gapBrokenPoints,
    };
  });

  const sparseTotal = allSparseSingle ? visuals.reduce((acc, v) => acc + v.validCount, 0) : 0;
  const sparseHeadline = allSparseSingle
    ? (labels?.onlySamples ? labels.onlySamples(sparseTotal) : `Only ${sparseTotal} samples`)
    : '';

  return {
    height: totalHeight,
    usesEndLabel: useEndLabel,
    resolvedUnit: primaryScale.unit || formatUnitLabel(unit),
    summaryText: `${series.length} series, ${validValues.length} samples`,
    degraded: allSparseSingle
      ? {
          shape: 'sparse',
          headline: sparseHeadline,
          sampleCount: sparseTotal,
          seriesName: series.length === 1 ? visuals[0]?.name : undefined,
          unit: primaryScale.unit || unit,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        }
      : undefined,
    option: {
      // The animated clipping frame can interpolate a line's end label through a missing sample (NaN).
      // Keep the panel fade, and paint labelled series at their final coordinates.
      animation: isStatic || useEndLabel ? false : undefined,
      color: visuals.length > 0 ? visuals.map(v => v.color) : rt.colors.categorical,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'axis',
            axisPointer: {
              type: 'line',
              lineStyle: { color: rt.colors.axis, width: 1, type: 'solid' as const },
            },
            formatter: (raw: unknown) => {
              const items = (Array.isArray(raw) ? raw : [raw]) as {
                seriesName?: string;
                seriesIndex?: number;
                value?: [number, number | null];
              }[];
              const ts = items[0]?.value?.[0];
              const header =
                typeof ts === 'number'
                  ? indexed ? '#' + (ts + 1) : formatDateTime(ts, timezone, {
                      month: '2-digit',
                      day: '2-digit',
                      hour: '2-digit',
                      minute: '2-digit',
                      second: spanMs <= 5 * 60_000 ? '2-digit' : undefined,
                      hourCycle: 'h23',
                    })
                  : '';
              const sorted = [...items].sort((a, b) => {
                const av = a.value?.[1];
                const bv = b.value?.[1];
                const va = typeof av === 'number' ? av : -Infinity;
                const vb = typeof bv === 'number' ? bv : -Infinity;
                return vb - va;
              });
              const lines = sorted
                .map(item => {
                  const v = item.value?.[1];
                  const vis = visuals[item.seriesIndex ?? 0];
                  const itemScale = scaleByAxis.get(vis?.axis ?? 0) ?? primaryScale;
                  const formatted = v === null || v === undefined ? '—' : formatScaledValue(v, itemScale, true);
                  return `${safeRichText(item.seriesName || vis?.name || '')}: ${safeRichText(formatted)}`;
                })
                .filter(Boolean);
              return header ? `${safeRichText(header)}\n${lines.join('\n')}` : lines.join('\n');
            },
          },
      ...(showBottomLegend ? {
        legend: {
          bottom: 0,
          left: 0,
          type: 'scroll',
          itemWidth: 12,
          itemHeight: 2,
          selected,
          textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
        },
      } : hiddenSeries?.size ? { legend: { show: false, selected } } : {}),
      ...(visualMaps.length ? { visualMap: visualMaps.length === 1 ? visualMaps[0] : visualMaps } : {}),
      grid: isSinglePanel ? grids[0] : grids,
      xAxis: isSinglePanel ? xAxes[0] : xAxes,
      yAxis: isSinglePanel ? yAxes[0] : yAxes,
      series: echartsSeries,
    },
  };
}

function buildBarOption(
  data: ChartBlockData,
  stacked: boolean,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const rows = data.categories ?? [];
  if (rows.length === 0) return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const { compact, narrow, labels: compileLabels } = opts;

  const labels: string[] = [];
  const labelKeys = new Map<string, string>();
  const seriesNames: string[] = [];
  const cellSemantic = new Map<string, Map<string, string>>();
  const seriesRowSemantics = new Map<string, Set<string>>();
  const matrix = new Map<string, Map<string, number>>();
  const allValues: number[] = [];

  for (const r of rows) {
    if (!labels.includes(r.label)) labels.push(r.label);
    if (r.key) labelKeys.set(r.label, r.key);
    const sName = r.series || 'value';
    if (!seriesNames.includes(sName)) seriesNames.push(sName);
    if (r.semantic) {
      const semRow = cellSemantic.get(r.label) ?? new Map<string, string>();
      semRow.set(sName, r.semantic);
      cellSemantic.set(r.label, semRow);
    }
    const semSet = seriesRowSemantics.get(sName) ?? new Set<string>();
    semSet.add(r.semantic ?? '');
    seriesRowSemantics.set(sName, semSet);
    const g = matrix.get(r.label) ?? new Map<string, number>();
    const nextVal = (g.get(sName) ?? 0) + r.value;
    g.set(sName, nextVal);
    matrix.set(r.label, g);
  }
  const seriesSemantic = new Map<string, string>();
  if (seriesNames.length > 1) {
    for (const [sName, semSet] of seriesRowSemantics.entries()) {
      if (semSet.size === 1) {
        const [only] = semSet;
        if (only) seriesSemantic.set(sName, only);
      }
    }
  }
  for (const g of matrix.values()) {
    if (stacked) {
      let sum = 0;
      for (const v of g.values()) sum += v;
      allValues.push(sum);
    } else {
      for (const v of g.values()) allValues.push(v);
    }
  }

  const unit = data.unit || rows[0]?.unit || '';
  const scale = pickScale(allValues, unit);
  const hasLongLabels = labels.some(l => labelVisualLength(l) > 12);
  const horizontal =
    data.orientation === 'horizontal' ||
    (data.orientation !== 'vertical' &&
      !stacked &&
      (data.palette === 'rank' ||
        labels.length > (narrow ? 4 : 8) ||
        hasLongLabels ||
        (narrow && labels.some(l => labelVisualLength(l) > 8))));
  const rotateLabels = !narrow && !horizontal && labels.length >= 4 && labels.some(l => labelVisualLength(l) > 10);
  const highlightIds = new Set(data.highlight?.ids ?? []);
  const thresholdVal = resolveThreshold(data);
  const showLegend = seriesNames.length > 1;
  const isPercentFixed = isPercentWaterlineChart(data, unit, allValues, stacked, seriesNames.length);
  const directLabeledSingle = !stacked && seriesNames.length === 1;

  const catAxis = {
    type: 'category' as const,
    data: labels,
    inverse: horizontal,
    axisLine: { lineStyle: { color: rt.colors.axis, width: isSlide ? 1.5 : 1 } },
    axisTick: { show: false },
    axisLabel: {
      color: rt.colors.text,
      fontFamily: rt.fontFamily,
      fontSize: rt.fontSize.label,
      rotate: rotateLabels ? 30 : 0,
      interval: rotateLabels && labels.length <= 12 ? 0 : undefined,
      formatter: (val: string) => safeRichText(middleEllipsis(val, horizontal ? 28 : rotateLabels ? 18 : 16)),
      hideOverlap: !horizontal && !rotateLabels,
    },
  };

  const valAxis = {
    type: 'value' as const,
    min: 0,
    max: isPercentFixed ? (unit === 'ratio' ? 1 : 100) : undefined,
    interval: isPercentFixed ? (unit === 'ratio' ? 0.25 : 25) : undefined,
    splitNumber: rt.axis.tickCount,
    minInterval: isPercentFixed ? undefined : Math.max(valueAxisInterval(unit) ?? 0, scale.divisor / 10 ** scale.digits),
    name: !directLabeledSingle && scale.unit ? scale.unit : undefined,
    nameTextStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.tick },
    axisLine: { show: false },
    axisTick: { show: false },
    splitLine: {
      show: !directLabeledSingle,
      lineStyle: { color: rt.colors.grid, type: 'solid' as const, width: rt.mode === 'print-a4' ? 0.67 : 1 },
    },
    axisLabel: {
      show: !directLabeledSingle,
      color: rt.colors.muted,
      fontFamily: rt.fontFamily,
      fontSize: rt.fontSize.tick,
      formatter: (val: number) => safeRichText(formatScaledValue(val, scale, false)),
    },
  };

  const extraThresholds = data.thresholds ?? [];
  const thresholdLines: Record<string, unknown>[] = [];
  // Labels on a vertical threshold line sit upright above it instead of turning with the line.
  const thresholdLabelPosition = horizontal ? ('start' as const) : ('insideEndTop' as const);
  if (thresholdVal !== null) {
    const thrColor = rt.colors.warn;
    thresholdLines.push({
      [horizontal ? 'xAxis' : 'yAxis']: thresholdVal,
      lineStyle: { color: thrColor, type: [4, 3], width: isSlide ? 1.5 : 1 },
      label: {
        show: true,
        formatter: () => safeRichText(resolveThresholdLabel(formatScaledValue(thresholdVal, scale, true), compileLabels)),
        color: thrColor,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.annotation,
        position: thresholdLabelPosition,
      },
    });
  } else if (extraThresholds.length > 0) {
    for (const thr of extraThresholds) {
      const thrColor = thr.tone === 'bad' ? rt.colors.bad : thr.tone === 'warn' ? rt.colors.warn : rt.colors.muted;
      thresholdLines.push({
        [horizontal ? 'xAxis' : 'yAxis']: thr.value,
        lineStyle: { color: thrColor, type: [4, 3], width: isSlide ? 1.5 : 1 },
        label: {
          show: true,
          formatter: () => safeRichText(formatMetricValue(thr.value, thr.unit || unit)),
          color: thrColor,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.annotation,
          position: thresholdLabelPosition,
        },
      });
    }
  }

  const badThreshold = extraThresholds.find(t => t.tone === 'bad')?.value ?? thresholdVal;
  const warnThreshold = extraThresholds.find(t => t.tone === 'warn')?.value;

  let catCursor = 0;
  const echartsSeries = seriesNames.map((sName, idx) => {
    const semColor = resolveBarSemanticColor(seriesSemantic.get(sName), rt);
    const baseColor = semColor ?? rt.colors.categorical[catCursor++ % rt.colors.categorical.length];
    return {
      name: sName,
      type: 'bar' as const,
      stack: stacked ? 'total' : undefined,
      barWidth: horizontal ? (isSlide ? 22 : 16) : undefined,
      barMaxWidth: 32,
      showBackground: isPercentFixed,
      backgroundStyle: isPercentFixed
        ? { color: rt.colors.grid, borderRadius: 0 }
        : undefined,
      label: directLabeledSingle
        ? {
            show: true,
            position: horizontal ? ('right' as const) : ('top' as const),
            distance: 6,
            color: rt.colors.text,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
            fontWeight: 600,
            formatter: (raw: unknown) => {
              const entry = raw as { value?: number | { value?: number } };
              const num = typeof entry.value === 'number' ? entry.value : (entry.value?.value ?? 0);
              return safeRichText(formatScaledValue(num, scale, true));
            },
          }
        : undefined,
      itemStyle: {
        color: baseColor,
        borderRadius: 0,
      },
      markLine:
        idx === 0 && thresholdLines.length > 0
          ? { silent: true, symbol: 'none', data: thresholdLines }
          : undefined,
      data: labels.map(label => {
        const v = matrix.get(label)?.get(sName) ?? 0;
        const key = labelKeys.get(label) || label;
        const isHl = highlightIds.has(key) || highlightIds.has(label);
        if (isHl) {
          return {
            value: v,
            itemStyle: { color: rt.colors.text, borderRadius: 0 },
          };
        }
        if (directLabeledSingle) {
          if (badThreshold !== null && badThreshold !== undefined && v >= badThreshold) {
            return { value: v, itemStyle: { color: rt.colors.bad, borderRadius: 0 } };
          }
          if (warnThreshold !== undefined && v >= warnThreshold) {
            return { value: v, itemStyle: { color: rt.colors.warn, borderRadius: 0 } };
          }
        }
        if (!seriesSemantic.has(sName)) {
          const cellSemColor = resolveBarSemanticColor(cellSemantic.get(label)?.get(sName), rt);
          if (cellSemColor) {
            return { value: v, itemStyle: { color: cellSemColor, borderRadius: 0 } };
          }
        }
        if (directLabeledSingle && isPercentFixed) {
          const pctVal = unit === 'ratio' ? v * 100 : v;
          if (pctVal >= 90) return { value: v, itemStyle: { color: rt.colors.bad, borderRadius: 0 } };
          if (pctVal >= 80) return { value: v, itemStyle: { color: rt.colors.warn, borderRadius: 0 } };
        }
        return v;
      }),
    };
  });

  const dynHeight = horizontal
    ? Math.max(108, Math.min(380, labels.length * 30 + (showLegend ? 52 : 28)))
    : (compact ? 196 : 220) + (rotateLabels ? 20 : 0);

  return {
    sourceRows: (series, index) => rows.flatMap((row, i) =>
      row.label === labels[index] && (row.series || 'value') === seriesNames[series] ? [i] : []),
    height: dynHeight,
    resolvedUnit: scale.unit || formatUnitLabel(unit),
    summaryText: `${labels.length} categories`,
    option: {
      animation: isStatic ? false : undefined,
      color: rt.colors.categorical,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'axis',
            axisPointer: { type: 'shadow' },
            formatter: (raw: unknown) => {
              const items = Array.isArray(raw) ? raw : [raw];
              const first = items[0] as { axisValueLabel?: string } | undefined;
              const header = first?.axisValueLabel ? safeRichText(first.axisValueLabel) : '';
              const lines = items.map(entry => {
                const item = entry as { seriesName?: string; value?: number | { value?: number } };
                const num = typeof item.value === 'number' ? item.value : item.value?.value ?? 0;
                const prefix = showLegend && item.seriesName ? `${safeRichText(item.seriesName)}: ` : '';
                return `${prefix}${safeRichText(formatScaledValue(num, scale, true))}`;
              });
              return header ? `${header}\n${lines.join('\n')}` : lines.join('\n');
            },
          },
      ...(showLegend
        ? {
            legend: {
              bottom: 0,
              left: 0,
              type: 'scroll',
              itemWidth: 12,
              itemHeight: 8,
              textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
            },
          }
        : {}),
      grid: {
        // Threshold labels sit above vertical threshold lines, so horizontal bars keep room for them.
        top: horizontal && thresholdLines.length > 0 ? 24 : !directLabeledSingle && scale.unit ? 26 : directLabeledSingle && !horizontal ? 24 : 12,
        right: horizontal && directLabeledSingle ? (isSlide ? 84 : 72) : rt.grid.right,
        bottom: showLegend ? 36 : horizontal ? 8 : rotateLabels ? 36 : 18,
        left: isSlide ? 12 : rt.grid.left,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: horizontal ? valAxis : catAxis,
      yAxis: horizontal ? catAxis : valAxis,
      series: echartsSeries,
    },
  };
}

function buildPieOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const rawSlices = data.slices ?? [];
  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const { resolveSliceLabel, compact, labels } = opts;

  const normalized = rawSlices
    .map((s, idx) => ({
      source: idx,
      key: s.key,
      name: resolveSliceLabel(s.key, s.label) || String(idx + 1),
      value: Math.max(0, s.value),
      unit: s.unit || data.unit,
    }))
    .filter(s => s.value > 0);
  const total = normalized.reduce((sum, s) => sum + s.value, 0);
  if (normalized.length === 0 || total <= 0) return null;

  const sliceColor = (key: string | undefined, idx: number): string => {
    switch (key) {
      case 'pass':
      case 'fixed':
        return rt.colors.ok;
      case 'warn':
        return rt.colors.warn;
      case 'fail':
      case 'open':
        return rt.colors.bad;
      case 'nodata':
      case 'ignored':
        return rt.colors.neutral;
      case 'accepted':
        return rt.colors.categorical[0];
      default:
        return rt.colors.categorical[idx % rt.colors.categorical.length];
    }
  };

  // §3.6: <= 4 categories -> single 100% horizontal stacked proportional bar + direct labels
  if (normalized.length >= 2 && normalized.length <= 4) {
    return {
      sourceRows: series => normalized[series] ? [normalized[series].source] : [],
      height: compact ? 96 : 112,
      summaryText: `${normalized.length} categories, total ${formatNumber(total)}`,
      option: {
        animation: isStatic ? false : undefined,
        tooltip: isStatic
          ? { show: false }
          : {
              ...baseTooltip(rt),
              trigger: 'item',
              formatter: (raw: unknown) => {
                const item = raw as { seriesName?: string; data?: { rawVal?: number; pct?: number; unit?: string } };
                const rawVal = item.data?.rawVal ?? 0;
                const pct = formatPercent(rawVal / total);
                return `${safeRichText(item.seriesName || '')}: ${safeRichText(formatMetricValue(rawVal, item.data?.unit))} (${pct})`;
              },
            },
        legend: {
          bottom: 4,
          left: 0,
          itemWidth: 10,
          itemHeight: 10,
          textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
          formatter: (name: string) => {
            const match = normalized.find(s => s.name === name);
            if (!match) return name;
            const pct = formatPercent(match.value / total);
            return `${name} ${formatMetricValue(match.value, match.unit)} (${pct})`;
          },
        },
        grid: { top: 12, right: 8, bottom: 38, left: 8 },
        xAxis: { type: 'value', min: 0, max: 100, show: false },
        yAxis: { type: 'category', data: [''], show: false },
        series: normalized.map((s, idx) => {
          const pct = Math.round((s.value / total) * 1000) / 10;
          const color = sliceColor(s.key, idx);
          return {
            name: s.name,
            type: 'bar' as const,
            stack: 'share',
            barWidth: isSlide ? 26 : 22,
            itemStyle: { color, borderRadius: 0 },
            label: {
              show: pct >= 14,
              position: 'inside' as const,
              color: isStatic ? '#ffffff' : rt.colors.background,
              fontFamily: rt.fontFamily,
              fontSize: rt.fontSize.annotation,
              fontWeight: 600,
              formatter: () => formatPercent(s.value / total),
            },
            data: [{ value: pct, rawVal: s.value, pct, unit: s.unit }],
          };
        }),
      },
    };
  }

  // §3.6: 1 proportion -> keep single donut with centered big number
  if (normalized.length === 1) {
    const only = normalized[0];
    const color = sliceColor(only.key, 0);
    return {
      sourceRows: () => [only.source],
      height: compact ? 168 : 196,
      summaryText: `${only.name} ${formatMetricValue(only.value, only.unit)}`,
      option: {
        animation: isStatic ? false : undefined,
        series: [
          {
            type: 'pie' as const,
            radius: ['62%', '80%'],
            center: ['50%', '50%'],
            label: {
              show: true,
              position: 'center' as const,
              formatter: () => safeRichText(`${formatMetricValue(only.value, only.unit)}\n${only.name}`),
              color: rt.colors.text,
              fontFamily: rt.fontFamily,
              fontSize: rt.fontSize.title,
              fontWeight: 600,
            },
            itemStyle: { color, borderRadius: 0 },
            data: [{ name: only.name, value: only.value }],
          },
        ],
      },
    };
  }

  // > 4 categories: merge tail into "Other" and render horizontal ranking bar (§3.3 + §3.6)
  const sorted = [...normalized].sort((a, b) => b.value - a.value);
  const top4 = sorted.slice(0, 4);
  const tailSum = sorted.slice(4).reduce((sum, s) => sum + s.value, 0);
  const collapsed = tailSum > 0
    ? [...top4, { key: 'other', name: labels?.other ?? 'Other', value: tailSum, unit: data.unit }]
    : top4;

  return {
    sourceRows: (_, index) => index === 4 ? sorted.slice(4).map(s => s.source)
      : top4[index] ? [top4[index].source] : [],
    height: Math.max(compact ? 176 : 204, collapsed.length * 32 + 24),
    summaryText: `${collapsed.length} categories, total ${formatNumber(total)}`,
    option: {
      animation: isStatic ? false : undefined,
      tooltip: isStatic ? { show: false } : { ...baseTooltip(rt), trigger: 'axis', axisPointer: { type: 'shadow' } },
      grid: { top: 8, right: 78, bottom: 8, left: 8, outerBoundsMode: 'same', outerBoundsContain: 'axisLabel' },
      xAxis: { type: 'value', min: 0, show: false },
      yAxis: {
        type: 'category',
        inverse: true,
        data: collapsed.map(s => s.name),
        axisLine: { lineStyle: { color: rt.colors.axis } },
        axisTick: { show: false },
        axisLabel: { color: rt.colors.text, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
      },
      series: [
        {
          type: 'bar' as const,
          barWidth: isSlide ? 20 : 16,
          itemStyle: { borderRadius: 0 },
          label: {
            show: true,
            position: 'right' as const,
            distance: 6,
            color: rt.colors.text,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
            formatter: (raw: unknown) => {
              const entry = raw as { dataIndex?: number };
              const item = collapsed[entry.dataIndex ?? 0];
              if (!item) return '';
              const pct = formatPercent(item.value / total);
              return safeRichText(`${formatMetricValue(item.value, item.unit)} (${pct})`);
            },
          },
          data: collapsed.map((s, idx) => ({
            value: s.value,
            itemStyle: { color: s.key === 'other' ? rt.colors.neutral : sliceColor(s.key, idx) },
          })),
        },
      ],
    },
  };
}

function buildHeatmapOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const pts = data.points ?? [];
  if (pts.length === 0) return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const { timezone, compact } = opts;

  const rawXs: string[] = [];
  const rawYs: string[] = [];
  for (const p of pts) {
    const xKey = String(p.x);
    const yKey = String(p.y);
    if (!rawXs.includes(xKey)) rawXs.push(xKey);
    if (!rawYs.includes(yKey)) rawYs.push(yKey);
  }
  const isTimeX = Boolean(data.time_x) || isEpochMsValues(rawXs);
  const xs = isTimeX ? [...rawXs].sort((a, b) => Number(a) - Number(b)) : rawXs;
  const sortedYs = sortHeatmapBuckets(rawYs);
  const xIndex = new Map(xs.map((x, idx) => [x, idx]));
  const yIndex = new Map(sortedYs.map((y, idx) => [y, idx]));
  const spanMs = xs.length > 1 ? Math.abs(Number(xs[xs.length - 1]) - Number(xs[0])) : 0;
  const formatX = (value: string) =>
    isTimeX && Number.isFinite(Number(value))
      ? formatTimePoint(Number(value), timezone, spanMs || 3_600_000)
      : value;

  const vals: number[] = [];
  const matrixData: [number, number, number][] = [];
  const cellSources: number[] = [];
  for (const [index, p] of pts.entries()) {
    if (typeof p.value !== 'number' || !Number.isFinite(p.value)) continue;
    const val = p.value;
    cellSources.push(index);
    vals.push(val);
    matrixData.push([xIndex.get(String(p.x)) ?? 0, yIndex.get(String(p.y)) ?? 0, val]);
  }
  if (matrixData.length === 0) return null;
  const minVal = Math.min(...vals);
  const maxVal = Math.max(...vals, minVal + 1e-6);
  const scale = pickScale(vals, data.unit ?? '');

  return {
    timeCategories: isTimeX ? xs.map(Number) : undefined,
    sourceRows: (_, index) => cellSources[index] != null ? [cellSources[index]] : [],
    height: Math.max(compact ? 184 : 200, Math.min(360, sortedYs.length * 28 + 72)),
    summaryText: `${xs.length} × ${sortedYs.length} heatmap`,
    option: {
      animation: isStatic ? false : undefined,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'item',
            formatter: (raw: unknown) => {
              const item = raw as { value?: [number, number, number] };
              const [xi, yi, val] = item.value ?? [0, 0, 0];
              const formatted = formatScaledValue(val, scale, true);
              return `${safeRichText(formatX(xs[xi] ?? ''))} · ${safeRichText(sortedYs[yi] ?? '')}\n${safeRichText(formatted)}`;
            },
          },
      grid: {
        top: 12,
        right: 16,
        bottom: 46,
        left: 10,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'category',
        data: xs,
        axisLine: { lineStyle: { color: rt.colors.axis } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.tick, hideOverlap: true, formatter: formatX },
      },
      yAxis: {
        type: 'category',
        data: sortedYs,
        axisLine: { lineStyle: { color: rt.colors.axis } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: {
          color: rt.colors.text,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.label,
          formatter: (val: string) => safeRichText(middleEllipsis(val, 18)),
        },
      },
      visualMap: {
        min: minVal,
        max: maxVal,
        orient: 'horizontal',
        left: 'center',
        bottom: 0,
        itemWidth: 10,
        itemHeight: 112,
        text: [formatScaledValue(maxVal, scale, true), formatScaledValue(minVal, scale, true)],
        textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.annotation },
        inRange: {
          color: rt.colors.sequential,
        },
      },
      series: [
        {
          type: 'heatmap',
          data: matrixData,
          itemStyle: {
            borderColor: rt.colors.background,
            borderWidth: 1.5,
            borderRadius: 0,
          },
          emphasis: {
            itemStyle: {
              borderColor: rt.colors.text,
              borderWidth: 1,
            },
          },
        },
      ],
    },
  };
}

/** §3.6: Replaces gauge/progress with a horizontal Bullet Bar (big number + 0–100% bar + 80/90 ticks). */
function buildGaugeOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const field = data.field;
  if (!field || field.state !== 'ok' || typeof field.value !== 'number') return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const raw = field.value;
  const unit = field.unit || data.unit;
  const pct = Math.max(0, Math.min(100, unit === 'ratio' ? raw * 100 : raw));
  const threshold = resolveThreshold(data);
  const thrPct = threshold === null ? null : unit === 'ratio' ? threshold * 100 : threshold;

  const badMark = thrPct ?? 90;
  const warnMark = thrPct !== null ? thrPct * 0.85 : 80;
  let barColor = rt.colors.categorical[0];
  if (pct >= badMark) barColor = rt.colors.bad;
  else if (pct >= warnMark) barColor = rt.colors.warn;

  const formattedVal = formatMetricValue(raw, unit);
  const markTicks = thrPct !== null
    ? [
        {
          xAxis: thrPct,
          lineStyle: { color: rt.colors.bad, type: [4, 3], width: isSlide ? 1.5 : 1 },
          label: {
            show: true,
            position: 'end' as const,
            formatter: () => formatPercent(thrPct, 'percent'),
            color: rt.colors.bad,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
          },
        },
      ]
    : [
        {
          xAxis: 80,
          lineStyle: { color: rt.colors.warn, type: [4, 3], width: 1 },
          label: {
            show: true,
            position: 'end' as const,
            formatter: () => formatPercent(80, 'percent'),
            color: rt.colors.warn,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
          },
        },
        {
          xAxis: 90,
          lineStyle: { color: rt.colors.bad, type: [4, 3], width: 1 },
          label: {
            show: true,
            position: 'end' as const,
            formatter: () => formatPercent(90, 'percent'),
            color: rt.colors.bad,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
          },
        },
      ];

  return {
    height: opts.compact ? 88 : 96,
    summaryText: formattedVal,
    option: {
      animation: isStatic ? false : undefined,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'item',
            formatter: () => safeRichText(formattedVal),
          },
      grid: { top: 18, right: isSlide ? 96 : 84, bottom: 22, left: 10 },
      xAxis: {
        type: 'value',
        min: 0,
        max: 100,
        splitNumber: 4,
        axisLine: { lineStyle: { color: rt.colors.axis } },
        axisTick: { show: true, length: 4, lineStyle: { color: rt.colors.axis } },
        splitLine: { show: false },
        axisLabel: {
          color: rt.colors.muted,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.tick,
          formatter: (val: number) => formatPercent(val, 'percent'),
        },
      },
      yAxis: {
        type: 'category',
        data: [''],
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { show: false },
      },
      series: [
        {
          type: 'bar',
          barWidth: isSlide ? 22 : 18,
          showBackground: true,
          backgroundStyle: { color: rt.colors.grid, borderRadius: 0 },
          itemStyle: { color: barColor, borderRadius: 0 },
          label: {
            show: true,
            position: 'right' as const,
            distance: 10,
            color: barColor === rt.colors.categorical[0] ? rt.colors.text : barColor,
            fontFamily: rt.fontFamily,
            fontSize: isSlide ? 20 : 18,
            fontWeight: 600,
            formatter: () => safeRichText(formattedVal),
          },
          markLine: {
            silent: true,
            symbol: 'none',
            data: markTicks,
          },
          data: [pct],
        },
      ],
    },
  };
}

function buildScatterOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const pts = data.points ?? [];
  if (pts.length === 0) return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const { timezone, compact } = opts;

  const numericX = pts.every(p => typeof p.x === 'number' && Number.isFinite(p.x));
  const numericY = pts.every(p => typeof p.y === 'number' && Number.isFinite(p.y));
  const timeX = numericX && pts.some(p => (p.x as number) > 1e11);
  const yNums = numericY ? pts.map(p => Number(p.y)) : [];
  const yScale = numericY ? pickScale(yNums, data.unit ?? '') : null;

  const grouped = new Map<string, typeof pts>();
  for (const p of pts) {
    const key = p.series || 'points';
    const list = grouped.get(key) ?? [];
    list.push(p);
    grouped.set(key, list);
  }
  const seriesEntries = [...grouped.entries()];
  const showLegend = seriesEntries.length > 1;
  const maxWeight = Math.max(1, ...pts.map(p => (typeof p.value === 'number' && p.value > 0 ? p.value : 1)));
  const spanMs = timeX && pts.length > 1
    ? Math.max(...pts.map(p => Number(p.x))) - Math.min(...pts.map(p => Number(p.x)))
    : 3_600_000;

  return {
    sourceRows: (series, index) => {
      const source = pts.indexOf(seriesEntries[series]?.[1][index]);
      return source < 0 ? [] : [source];
    },
    height: compact ? 200 : 244,
    summaryText: `${pts.length} points across ${seriesEntries.length} series`,
    option: {
      animation: isStatic ? false : undefined,
      color: rt.colors.categorical,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'item',
            formatter: (raw: unknown) => {
              const item = raw as { seriesName?: string; value?: [string | number, string | number, string?] };
              const [xv, yv, label] = item.value ?? ['', ''];
              const xText =
                timeX && typeof xv === 'number'
                  ? formatTimePoint(xv, timezone, spanMs)
                  : String(xv);
              const yText = typeof yv === 'number' && yScale ? formatScaledValue(yv, yScale, true) : String(yv);
              const head = label ? `${safeRichText(label)}\n` : showLegend && item.seriesName ? `${safeRichText(item.seriesName)}\n` : '';
              return `${head}${safeRichText(xText)}, ${safeRichText(yText)}`;
            },
          },
      ...(showLegend
        ? {
            legend: {
              bottom: 0,
              left: 0,
              type: 'scroll',
              itemWidth: 10,
              itemHeight: 10,
              textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
            },
          }
        : {}),
      grid: {
        top: yScale?.unit ? 26 : 14,
        right: rt.grid.right,
        bottom: showLegend ? 44 : rt.grid.bottom,
        left: rt.grid.left,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: numericX ? (timeX ? 'time' : 'value') : 'category',
        axisLine: { lineStyle: { color: rt.colors.axis } },
        axisTick: { show: true, length: 4, lineStyle: { color: rt.colors.axis } },
        splitLine: { show: false },
        axisLabel: {
          color: rt.colors.muted,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.tick,
          hideOverlap: true,
          formatter: timeX ? (val: number) => safeRichText(formatTimePoint(val, timezone, spanMs)) : undefined,
        },
      },
      yAxis: {
        type: numericY ? 'value' : 'category',
        name: yScale?.unit || undefined,
        nameTextStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.tick },
        minInterval: numericY ? valueAxisInterval(data.unit) : undefined,
        axisLine: { show: false },
        axisTick: { show: false },
        splitLine: { lineStyle: { color: rt.colors.grid, type: 'solid', width: rt.mode === 'print-a4' ? 0.67 : 1 } },
        axisLabel: {
          color: rt.colors.muted,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.tick,
          formatter: numericY && yScale ? (val: number) => safeRichText(formatScaledValue(val, yScale, false)) : undefined,
        },
      },
      series: seriesEntries.map(([name, group], idx) => ({
        name,
        type: 'scatter',
        itemStyle: { color: rt.colors.categorical[idx % rt.colors.categorical.length], opacity: 0.85 },
        symbolSize: (val: unknown) => {
          const tuple = val as [unknown, unknown, unknown, number?];
          const w = tuple?.[3];
          if (typeof w !== 'number' || w <= 0) return 8;
          return 6 + Math.round((w / maxWeight) * 14);
        },
        data: group.map(p => [p.x, p.y, p.label ?? '', p.value ?? 0]),
      })),
    },
  };
}

function buildSankeyOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const rawLinks = data.links ?? [];
  if (rawLinks.length === 0) return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';

  const nodeNames = new Set<string>(data.nodes ?? []);
  const agg = new Map<string, number>();
  for (const link of rawLinks) {
    if (!link.from || !link.to || link.from === link.to || link.value <= 0) continue;
    nodeNames.add(link.from);
    nodeNames.add(link.to);
    const key = `${link.from}\0${link.to}`;
    agg.set(key, (agg.get(key) ?? 0) + link.value);
  }
  if (agg.size === 0) return null;

  const adj = new Map<string, string[]>();
  const reachable = (from: string, target: string): boolean => {
    const seen = new Set<string>([from]);
    const stack = [from];
    while (stack.length > 0) {
      const cur = stack.pop()!;
      if (cur === target) return true;
      for (const nxt of adj.get(cur) ?? []) {
        if (!seen.has(nxt)) {
          seen.add(nxt);
          stack.push(nxt);
        }
      }
    }
    return false;
  };

  const links: { source: string; target: string; value: number }[] = [];
  for (const [key, value] of agg.entries()) {
    const sep = key.indexOf('\0');
    const source = key.slice(0, sep);
    const target = key.slice(sep + 1);
    if (reachable(target, source)) continue;
    links.push({ source, target, value });
    const list = adj.get(source) ?? [];
    list.push(target);
    adj.set(source, list);
  }
  if (links.length === 0) return null;

  const nodes = [...nodeNames].map((name, idx) => ({
    name,
    itemStyle: { color: rt.colors.categorical[idx % rt.colors.categorical.length], borderColor: rt.colors.axis },
  }));

  return {
    sourceRows: (_, index, type) => {
      const node = type === 'node' ? nodes[index]?.name : undefined;
      const visible = node ? links.filter(l => l.source === node || l.target === node) : links.slice(index, index + 1);
      return rawLinks.flatMap((link, i) => link.value > 0 &&
        visible.some(l => l.source === link.from && l.target === link.to) ? [i] : []);
    },
    height: Math.max(opts.compact ? 200 : 248, Math.min(380, nodes.length * 24 + 40)),
    summaryText: `${nodes.length} nodes, ${links.length} flows`,
    option: {
      animation: isStatic ? false : undefined,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'item',
            formatter: (raw: unknown) => {
              const item = raw as {
                dataType?: 'node' | 'edge';
                name?: string;
                value?: number;
                data?: { source?: string; target?: string; value?: number };
              };
              if (item.dataType === 'edge' && item.data) {
                return `${safeRichText(item.data.source || '')} -> ${safeRichText(item.data.target || '')}\n${formatNumber(item.data.value ?? 0)}`;
              }
              return `${safeRichText(item.name || '')}\n${formatNumber(item.value ?? 0)}`;
            },
          },
      series: [
        {
          type: 'sankey',
          left: 8,
          right: 88,
          top: 12,
          bottom: 12,
          nodeWidth: 12,
          nodeGap: 10,
          emphasis: { focus: 'adjacency' },
          lineStyle: {
            color: 'gradient',
            curveness: 0.45,
            opacity: 0.35,
          },
          label: {
            color: rt.colors.text,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
          },
          data: nodes,
          links,
        },
      ],
    },
  };
}

function containsFunction(value: unknown): boolean {
  return (
    typeof value === 'function' ||
    (typeof value === 'object' && value !== null && Object.values(value).some(containsFunction))
  );
}

export function compileChartOption(
  data: ChartBlockData,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  if (containsFunction(data)) return null;
  const kind: ChartKind = data.kind ?? 'line';
  switch (kind) {
    case 'line':
      return buildLineOrAreaOption(data, false, theme, opts);
    case 'area':
      return buildLineOrAreaOption(data, true, theme, opts);
    case 'bar':
      return buildBarOption(data, Boolean(data.stack), theme, opts);
    case 'stacked_bar':
      return buildBarOption(data, true, theme, opts);
    case 'pie':
    case 'donut':
      return buildPieOption(data, theme, opts);
    case 'heatmap':
      return buildHeatmapOption(data, theme, opts);
    case 'gauge':
    case 'progress':
      return buildGaugeOption(data, theme, opts);
    case 'scatter':
      return buildScatterOption(data, theme, opts);
    case 'sankey':
      return buildSankeyOption(data, theme, opts);
    default:
      return null;
  }
}
