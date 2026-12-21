import { formatClock, formatDateTime } from '../../../../lib/format';
import type { EChartsCoreOption } from '../../../../ui/chart/echartsCore';
import type { ChartTheme } from '../../../../ui/chart/theme';
import { chartWindow, cleanSeriesLabel } from '../../format';
import type { ChartBlockData, ChartSeries } from '../../types';
import { reportChartTheme, type ChartMode, type ReportChartTheme, type SeriesShape } from './reportChartTheme';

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
export function safeRichText(raw: string): string {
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

export function resolveReportTheme(
  theme: ChartTheme | ReportChartTheme,
  mode?: ChartMode,
  exportMode = false,
): ReportChartTheme {
  if (isReportChartTheme(theme)) return theme;
  const isLight = theme.scheme === 'light';
  const inferredMode: ChartMode = mode ?? (exportMode ? (isLight ? 'print-a4' : 'screen-dark') : (isLight ? 'screen-light' : 'screen-dark'));
  return reportChartTheme(inferredMode);
}

export function formatTimePoint(tsMs: number, timezone: string | undefined, spanMs: number, isFirstOnAxis = false): string {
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

export function formatWindowSpan(startMs: number, endMs: number, timezone: string | undefined): string {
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

export function baseTooltip(rt: ReportChartTheme): Record<string, unknown> {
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

export function resolveThreshold(data: ChartBlockData): number | null {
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

export const valueAxisInterval = (unit?: string) => (unit?.trim() === 'count' ? 1 : undefined);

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

export function computeNiceAxisMin(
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

export function resolveThresholdLabel(valueStr: string, labels?: ChartCompileLabels): string {
  if (labels?.threshold) return labels.threshold.replace('{{value}}', valueStr).trim();
  return `Threshold ${valueStr}`;
}
