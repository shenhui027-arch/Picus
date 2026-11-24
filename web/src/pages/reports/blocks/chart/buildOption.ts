import { formatClock, formatDateTime, formatNumber } from '../../../../lib/format';
import type { EChartsCoreOption } from '../../../../ui/chart/echartsCore';
import { seriesColor, type ChartTheme } from '../../../../ui/chart/theme';
import { cleanSeriesLabel, formatMetricValue, formatUnitLabel } from '../../format';
import type { ChartBlockData, ChartKind } from '../../types';

export interface CompiledChartOption {
  option: EChartsCoreOption;
  needsSankey: boolean;
  height: number;
  summaryText: string;
}

export interface LineSeriesVisual {
  index: number;
  name: string;
  axis: 0 | 1;
  unit?: string;
  color: string;
  dash: 'solid' | 'dashed' | 'dotted';
  lastValue: number | null;
  maxValue: number | null;
  maxAt: number | null;
  minValue: number | null;
  avgValue: number | null;
  semantic?: string;
  polarity?: string;
}

export interface CompileChartOpts {
  timezone?: string;
  compact?: boolean;
  resolveSliceLabel: (key?: string, fallback?: string) => string;
  hiddenSeries?: ReadonlySet<string>;
  externalLegend?: boolean;
  exportMode?: boolean;
  showPeakMarker?: boolean;
}

/** Prevents ZRender rich-text style tag injection (`{style|text}`) and strips HTML-like brackets safely. */
function safeRichText(raw: string): string {
  return raw.replace(/\{([^}|]+)\|/g, '($1|');
}

function formatTimePoint(tsMs: number, timezone: string | undefined, includeDate: boolean): string {
  const iso = new Date(tsMs).toISOString();
  if (!includeDate) return formatClock(iso, timezone, false);
  return formatDateTime(iso, timezone, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });
}

function baseTooltip(theme: ChartTheme): Record<string, unknown> {
  return {
    renderMode: 'richText',
    confine: true,
    backgroundColor: theme.panel2,
    borderColor: theme.lineStrong,
    borderWidth: 1,
    padding: [8, 10],
    textStyle: {
      color: theme.text,
      fontFamily: theme.fontSans,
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

const valueAxisInterval = (unit?: string) => unit?.trim() === 'count' ? 1 : undefined;

function resolveSemanticColor(semantic: string | undefined, theme: ChartTheme): string | null {
  switch (semantic) {
    case 'error':
      return theme.danger;
    case 'warn':
      return theme.warn;
    case 'info':
      return theme.series[0] ?? theme.accent;
    default:
      return null;
  }
}

/** Computes consistent colors, line styles, axis assignments, stats, and cleaned names for line/area series. */
export function resolveLineSeriesVisuals(data: ChartBlockData, theme: ChartTheme): LineSeriesVisual[] {
  const series = data.series ?? [];
  const unit = data.unit || series[0]?.unit;
  const axisUnits = data.axis_units;
  const warmPalette = [theme.danger, theme.warn, theme.series[1] ?? theme.ok];
  const coolPalette = [theme.accent, theme.series[0] ?? theme.accent, theme.series[5] ?? theme.ok];
  const capPalette = [theme.accent, theme.series[0] ?? theme.accent, theme.series[5] ?? theme.ok];
  const dashCycle: ('solid' | 'dashed' | 'dotted')[] = ['solid', 'dashed', 'dotted'];
  const usedNames = new Map<string, number>();

  return series.map((s, idx) => {
    const sUnit = s.unit || unit;
    const axis: 0 | 1 = axisUnits && s.axis === 1 ? 1 : 0;
    const peers = series.slice(0, idx).filter(row => (axisUnits && row.axis === 1 ? 1 : 0) === axis).length;
    const isLeftSignal = axisUnits ? axis === 0 : sUnit === '%' || sUnit === 'ratio';
    const semanticColor = resolveSemanticColor(s.semantic, theme);
    const color =
      data.palette === 'signals'
        ? (s.semantic === 'error' ? theme.danger : isLeftSignal ? warmPalette[peers % warmPalette.length] : coolPalette[peers % coolPalette.length])
        : semanticColor ??
          (data.palette === 'capacity'
            ? capPalette[idx % capPalette.length]
            : seriesColor(theme, idx));
    const dash: 'solid' | 'dashed' | 'dotted' = data.palette === 'signals' ? dashCycle[peers % dashCycle.length] : 'solid';

    let name = cleanSeriesLabel(s.label, s.labels, sUnit, idx);
    const count = usedNames.get(name) ?? 0;
    usedNames.set(name, count + 1);
    if (count > 0) name = `${name} #${count + 1}`;

    let lastValue: number | null = null;
    let maxValue: number | null = null;
    let maxAt: number | null = null;
    let minValue: number | null = null;
    let sum = 0;
    let validCount = 0;
    for (let i = 0; i < s.points.length; i += 1) {
      const pt = s.points[i];
      const ts = pt?.[0];
      const v = pt?.[1];
      if (typeof v === 'number' && Number.isFinite(v)) {
        lastValue = v;
        if (maxValue === null || v > maxValue) {
          maxValue = v;
          maxAt = typeof ts === 'number' ? ts : null;
        }
        if (minValue === null || v < minValue) {
          minValue = v;
        }
        sum += v;
        validCount += 1;
      }
    }
    const avgValue = validCount > 0 ? sum / validCount : null;

    return {
      index: idx,
      name,
      axis,
      unit: sUnit,
      color,
      dash,
      lastValue,
      maxValue,
      maxAt,
      minValue,
      avgValue,
      semantic: s.semantic,
      polarity: s.polarity,
    };
  });
}

function buildLineOrAreaOption(
  data: ChartBlockData,
  filled: boolean,
  theme: ChartTheme,
  opts: Pick<CompileChartOpts, 'timezone' | 'compact' | 'hiddenSeries' | 'externalLegend' | 'exportMode' | 'showPeakMarker'>,
): CompiledChartOption | null {
  const series = data.series ?? [];
  const validValues: number[] = [];
  const axis0Values: number[] = [];
  const axis1Values: number[] = [];
  const timestamps: number[] = [];
  const visuals = resolveLineSeriesVisuals(data, theme);

  series.forEach((s, idx) => {
    const axis = visuals[idx]?.axis ?? 0;
    for (const [ts, v] of s.points) {
      timestamps.push(ts);
      if (v !== null && Number.isFinite(v)) {
        validValues.push(v);
        if (axis === 1) axis1Values.push(v);
        else axis0Values.push(v);
      }
    }
  });
  if (series.length === 0 || validValues.length === 0 || timestamps.length === 0) return null;

  const { timezone, compact, hiddenSeries, externalLegend, exportMode = false, showPeakMarker = true } = opts;
  const minT = Math.min(...timestamps);
  const maxT = Math.max(...timestamps);
  const spanMs = Math.max(0, maxT - minT);
  const includeDate = spanMs > 20 * 3_600_000;
  const unit = data.unit || series[0]?.unit;
  const axisUnits = data.axis_units;
  const thresholdVal = resolveThreshold(data);

  const hlStart = typeof data.highlight?.start === 'number' ? data.highlight.start : null;
  const hlEnd = typeof data.highlight?.end === 'number' ? data.highlight.end : null;
  const showLegend = !externalLegend && series.length > 1;

  const selected: Record<string, boolean> = {};
  if (hiddenSeries && hiddenSeries.size > 0) {
    for (const v of visuals) {
      selected[v.name] = !hiddenSeries.has(v.name);
    }
  }

  // Pick at most one peak series per axis when there is a meaningful non-flat peak > 0.
  const peakSeriesIndexByAxis = new Map<0 | 1, number>();
  if (showPeakMarker) {
    for (const axis of [0, 1] as const) {
      let bestIdx = -1;
      let bestVal = -Infinity;
      visuals.forEach((v, idx) => {
        if (v.axis !== axis) return;
        if (v.maxValue === null || v.maxAt === null || v.maxValue <= 0) return;
        if (v.minValue !== null && v.maxValue <= v.minValue) return;
        if (v.maxValue > bestVal) {
          bestVal = v.maxValue;
          bestIdx = idx;
        }
      });
      if (bestIdx >= 0) peakSeriesIndexByAxis.set(axis, bestIdx);
    }
  }

  const gridLineColor = theme.gridLine ?? theme.panel2;
  const axisFontSize = exportMode ? 12 : 10;

  const echartsSeries = series.map((s, idx) => {
    const vis = visuals[idx];
    const sUnit = vis.unit;
    const isPrimary = idx === 0;
    const markLine =
      isPrimary && thresholdVal !== null
        ? {
            silent: true,
            symbol: 'none',
            lineStyle: { color: theme.warn, type: 'dashed' as const, width: 1.2 },
            label: {
              formatter: () => safeRichText(formatMetricValue(thresholdVal, sUnit)),
              color: theme.warn,
              fontFamily: theme.fontMono,
              fontSize: exportMode ? 11 : 10,
              position: 'insideEndTop' as const,
            },
            data: [{ yAxis: thresholdVal }],
          }
        : undefined;

    const markArea =
      isPrimary && hlStart !== null && hlEnd !== null
        ? {
            silent: true,
            itemStyle: { color: theme.accent, opacity: 0.12 },
            data: [[{ xAxis: hlStart }, { xAxis: hlEnd }]],
          }
        : undefined;

    const showPeak = peakSeriesIndexByAxis.get(vis.axis) === idx && vis.maxValue !== null && vis.maxAt !== null;
    const peakRatio = showPeak && spanMs > 0 ? (vis.maxAt! - minT) / spanMs : 0.5;
    const peakAlign: 'left' | 'center' | 'right' =
      peakRatio < 0.22 ? 'left' : peakRatio > 0.78 ? 'right' : 'center';
    const markPoint = showPeak
      ? {
          silent: true,
          symbol: 'circle',
          symbolSize: exportMode ? 8 : 6,
          itemStyle: { color: vis.color, borderColor: theme.panel, borderWidth: 2 },
          label: {
            show: true,
            position: 'top' as const,
            align: peakAlign,
            distance: 6,
            formatter: () => {
              const valStr = formatMetricValue(vis.maxValue!, sUnit);
              if (exportMode && vis.maxAt !== null) {
                return safeRichText(`${valStr} @ ${formatTimePoint(vis.maxAt, timezone, includeDate)}`);
              }
              return safeRichText(valStr);
            },
            color: theme.text,
            backgroundColor: theme.panel,
            borderColor: vis.color,
            borderWidth: 1,
            borderRadius: 4,
            padding: exportMode ? [3, 7] : [2, 5],
            fontFamily: theme.fontMono,
            fontSize: exportMode ? 11.5 : 10,
            fontWeight: 600,
          },
          data: [{ coord: [vis.maxAt!, vis.maxValue!] }],
        }
      : undefined;

    const showArea = filled || series.length === 1;
    return {
      name: vis.name,
      type: 'line' as const,
      yAxisIndex: vis.axis,
      showSymbol: s.points.length <= 2,
      symbolSize: 5,
      smooth: false,
      connectNulls: false,
      lineStyle: {
        width: exportMode ? 2.4 : 1.8,
        color: vis.color,
        type: data.palette === 'signals' ? vis.dash : undefined,
      },
      itemStyle: { color: vis.color },
      areaStyle: showArea
        ? {
            color: {
              type: 'linear' as const,
              x: 0,
              y: 0,
              x2: 0,
              y2: 1,
              colorStops: [
                { offset: 0, color: vis.color },
                { offset: 1, color: theme.bg },
              ],
            },
            opacity: filled ? (exportMode ? 0.18 : 0.22) : 0.08,
          }
        : undefined,
      emphasis: { focus: 'series' as const },
      markLine,
      markArea,
      markPoint,
      data: s.points.map(([ts, v]) => [ts, v]),
    };
  });

  const nonNegAxis0 = axis0Values.length === 0 || axis0Values.every(v => v >= 0);
  const nonNegAxis1 = axis1Values.length === 0 || axis1Values.every(v => v >= 0);

  const valueAxis = (axisUnit: string | undefined, color: string, right = false, minZero = true) => ({
    type: 'value' as const,
    position: right ? 'right' as const : 'left' as const,
    min: minZero ? 0 : undefined,
    name: axisUnits ? formatUnitLabel(axisUnit) || undefined : undefined,
    nameGap: exportMode ? 14 : 10,
    nameTextStyle: { color, fontFamily: theme.fontMono, fontSize: axisFontSize },
    splitNumber: 4,
    minInterval: valueAxisInterval(axisUnit),
    axisLine: { show: false },
    axisTick: { show: false },
    splitLine: {
      show: !right,
      lineStyle: { color: gridLineColor, type: exportMode ? 'solid' as const : 'dashed' as const, width: 1 },
    },
    axisLabel: {
      color,
      fontFamily: theme.fontMono,
      fontSize: axisFontSize,
      formatter: (val: number) => safeRichText(formatMetricValue(val, axisUnit)),
    },
  });

  const hasPeak = peakSeriesIndexByAxis.size > 0;

  return {
    needsSankey: false,
    height: compact ? 184 : 238,
    summaryText: `${series.length} series, ${validValues.length} samples`,
    option: {
      animation: exportMode ? false : undefined,
      color: theme.series,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'axis',
        axisPointer: {
          type: 'cross',
          lineStyle: { color: theme.lineStrong, width: 1, type: 'dashed' as const },
          crossStyle: { color: theme.lineStrong, width: 1, type: 'dashed' as const },
          label: {
            backgroundColor: theme.panel2,
            borderColor: theme.lineStrong,
            borderWidth: 1,
            color: theme.text,
            fontFamily: theme.fontMono,
            fontSize: 10,
          },
        },
        formatter: (raw: unknown) => {
          const items = Array.isArray(raw) ? raw : [raw];
          const first = items[0] as { value?: [number, number | null] } | undefined;
          const ts = first?.value?.[0];
          const header =
            typeof ts === 'number'
              ? formatClock(new Date(ts).toISOString(), timezone, includeDate)
              : '';
          const lines = items
            .map((entry) => {
              const item = entry as { seriesName?: string; seriesIndex?: number; value?: [number, number | null] };
              const v = item.value?.[1];
              const vis = visuals[item.seriesIndex ?? 0];
              const sUnit = vis?.unit || unit;
              const formatted = v === null || v === undefined ? '—' : formatMetricValue(v, sUnit);
              return `${safeRichText(item.seriesName || vis?.name || '')}: ${safeRichText(formatted)}`;
            })
            .filter(Boolean);
          return header ? `${safeRichText(header)}\n${lines.join('\n')}` : lines.join('\n');
        },
      },
      legend: externalLegend
        ? { show: false, selected }
        : showLegend
          ? {
              top: 0,
              left: 0,
              type: 'scroll',
              itemWidth: 10,
              itemHeight: 3,
              selected,
              textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: exportMode ? 12 : 11 },
            }
          : undefined,
      grid: {
        top: exportMode
          ? (axisUnits ? 48 : hasPeak ? 42 : 22)
          : externalLegend
            ? (axisUnits ? (hasPeak ? 38 : 28) : (hasPeak ? 28 : 14))
            : axisUnits
              ? 48
              : showLegend
                ? 36
                : hasPeak
                  ? 28
                  : 14,
        right: axisUnits ? 14 : 16,
        bottom: exportMode ? 24 : 22,
        left: 10,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'time',
        boundaryGap: false,
        splitNumber: exportMode ? 5 : undefined,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { lineStyle: { color: theme.lineStrong } },
        splitLine: { show: false },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: axisFontSize,
          hideOverlap: true,
          formatter: (val: number) => safeRichText(formatTimePoint(val, timezone, includeDate)),
        },
      },
      yAxis: axisUnits
        ? [
            valueAxis(axisUnits[0], theme.danger, false, nonNegAxis0),
            valueAxis(axisUnits[1], theme.accent, true, nonNegAxis1),
          ]
        : valueAxis(unit, theme.dim, false, nonNegAxis0),
      series: echartsSeries,
    },
  };
}

function buildBarOption(
  data: ChartBlockData,
  stacked: boolean,
  theme: ChartTheme,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const rows = data.categories ?? [];
  if (rows.length === 0) return null;

  const labels: string[] = [];
  const labelKeys = new Map<string, string>();
  const seriesNames: string[] = [];
  const seriesSemantic = new Map<string, string>();
  const matrix = new Map<string, Map<string, number>>();
  for (const r of rows) {
    if (!labels.includes(r.label)) labels.push(r.label);
    if (r.key) labelKeys.set(r.label, r.key);
    const sName = r.series || 'value';
    if (!seriesNames.includes(sName)) seriesNames.push(sName);
    if (r.semantic && !seriesSemantic.has(sName)) seriesSemantic.set(sName, r.semantic);
    const g = matrix.get(r.label) ?? new Map<string, number>();
    g.set(sName, (g.get(sName) ?? 0) + r.value);
    matrix.set(r.label, g);
  }

  const unit = data.unit || rows[0]?.unit;
  const horizontal = data.orientation === 'horizontal' || labels.length > 8;
  const highlightIds = new Set(data.highlight?.ids ?? []);
  const thresholdVal = resolveThreshold(data);
  const showLegend = seriesNames.length > 1;
  const isPercentFixed = data.scale === 'percent_fixed' && !stacked;
  const gridLineColor = theme.gridLine ?? theme.panel2;
  const axisFontSize = exportMode ? 12 : 10;

  const catAxis = {
    type: 'category' as const,
    data: labels,
    inverse: horizontal,
    axisLine: { lineStyle: { color: theme.line } },
    axisTick: { show: false },
    axisLabel: {
      color: theme.muted,
      fontFamily: theme.fontSans,
      fontSize: exportMode ? 12 : 11,
      width: horizontal ? 128 : 86,
      overflow: 'truncate' as const,
      hideOverlap: !horizontal,
    },
  };
  const valAxis = {
    type: 'value' as const,
    min: isPercentFixed ? 0 : undefined,
    max: isPercentFixed ? 100 : undefined,
    interval: isPercentFixed ? 25 : undefined,
    splitNumber: 4,
    minInterval: isPercentFixed ? undefined : valueAxisInterval(unit),
    axisLine: { show: false },
    axisTick: { show: false },
    splitLine: {
      lineStyle: { color: gridLineColor, type: exportMode ? 'solid' as const : 'dashed' as const, width: 1 },
    },
    axisLabel: {
      color: theme.dim,
      fontFamily: theme.fontMono,
      fontSize: axisFontSize,
      formatter: (val: number) => safeRichText(formatMetricValue(val, unit)),
    },
  };

  const extraThresholds = data.thresholds ?? [];
  const thresholdLines: Record<string, unknown>[] = [];
  if (thresholdVal !== null) {
    thresholdLines.push({
      [horizontal ? 'xAxis' : 'yAxis']: thresholdVal,
      lineStyle: { color: theme.warn, type: 'dashed' as const, width: 1.2 },
      label: {
        show: true,
        formatter: () => safeRichText(formatMetricValue(thresholdVal, unit)),
        color: theme.warn,
        fontFamily: theme.fontMono,
        fontSize: exportMode ? 11 : 10,
        position: 'insideEndTop' as const,
      },
    });
  } else if (extraThresholds.length > 0) {
    for (const thr of extraThresholds) {
      const thrColor = thr.tone === 'bad' ? theme.danger : thr.tone === 'warn' ? theme.warn : theme.accent;
      thresholdLines.push({
        [horizontal ? 'xAxis' : 'yAxis']: thr.value,
        lineStyle: { color: thrColor, type: 'dashed' as const, width: 1.2 },
        label: {
          show: true,
          formatter: () => safeRichText(formatMetricValue(thr.value, thr.unit || unit)),
          color: thrColor,
          fontFamily: theme.fontMono,
          fontSize: exportMode ? 11 : 10,
          position: 'insideEndTop' as const,
        },
      });
    }
  }

  const echartsSeries = seriesNames.map((sName, idx) => {
    const semanticColor = resolveSemanticColor(seriesSemantic.get(sName), theme);
    const color = semanticColor ?? (data.palette === 'rank' ? theme.accent : seriesColor(theme, idx));
    return {
      name: sName,
      type: 'bar' as const,
      stack: stacked ? 'total' : undefined,
      barMaxWidth: 26,
      showBackground: isPercentFixed,
      backgroundStyle: isPercentFixed
        ? { color: theme.panel2, borderRadius: horizontal ? [0, 4, 4, 0] : [4, 4, 0, 0] }
        : undefined,
      label: isPercentFixed
        ? {
            show: true,
            position: horizontal ? 'right' as const : 'top' as const,
            distance: 6,
            color: theme.text,
            fontFamily: theme.fontMono,
            fontSize: exportMode ? 12 : 11,
            fontWeight: 600,
            formatter: (raw: unknown) => {
              const entry = raw as { value?: number | { value?: number } };
              const num = typeof entry.value === 'number' ? entry.value : (entry.value?.value ?? 0);
              return safeRichText(formatMetricValue(num, unit));
            },
          }
        : undefined,
      itemStyle: {
        color,
        borderRadius: stacked ? 0 : horizontal ? [0, 3, 3, 0] : [3, 3, 0, 0],
      },
      markLine:
        idx === 0 && thresholdLines.length > 0
          ? {
              silent: true,
              symbol: 'none',
              data: thresholdLines,
            }
          : undefined,
      data: labels.map((label) => {
        const v = matrix.get(label)?.get(sName) ?? 0;
        const key = labelKeys.get(label) || label;
        const isHl = highlightIds.has(key) || highlightIds.has(label);
        if (isHl) {
          return {
            value: v,
            itemStyle: {
              color: theme.accent,
              borderColor: theme.text,
              borderWidth: 1,
            },
          };
        }
        if (isPercentFixed && seriesNames.length === 1 && extraThresholds.length > 0) {
          const itemColor = v >= 90 ? theme.danger : v >= 80 ? theme.warn : color;
          if (itemColor !== color) {
            return { value: v, itemStyle: { color: itemColor } };
          }
        }
        return v;
      }),
    };
  });

  const dynHeight = horizontal
    ? Math.max(compact ? 175 : 210, Math.min(380, labels.length * 30 + (showLegend ? 56 : 36)))
    : compact
      ? 185
      : 228;

  return {
    needsSankey: false,
    height: dynHeight,
    summaryText: `${labels.length} categories`,
    option: {
      animation: exportMode ? false : undefined,
      color: theme.series,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (raw: unknown) => {
          const items = Array.isArray(raw) ? raw : [raw];
          const first = items[0] as { axisValueLabel?: string } | undefined;
          const header = first?.axisValueLabel ? safeRichText(first.axisValueLabel) : '';
          const lines = items.map((entry) => {
            const item = entry as { seriesName?: string; value?: number | { value?: number } };
            const num = typeof item.value === 'number' ? item.value : item.value?.value ?? 0;
            const prefix = showLegend && item.seriesName ? `${safeRichText(item.seriesName)}: ` : '';
            return `${prefix}${safeRichText(formatMetricValue(num, unit))}`;
          });
          return header ? `${header}\n${lines.join('\n')}` : lines.join('\n');
        },
      },
      legend: showLegend
        ? {
            top: 0,
            left: 0,
            type: 'scroll',
            itemWidth: 10,
            itemHeight: 10,
            textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: exportMode ? 12 : 11 },
          }
        : undefined,
      grid: {
        top: showLegend ? 32 : isPercentFixed && !horizontal ? 24 : 14,
        right: horizontal && isPercentFixed ? (exportMode ? 64 : 54) : 16,
        bottom: 18,
        left: 10,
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
  donut: boolean,
  theme: ChartTheme,
  resolveSliceLabel: (key?: string, fallback?: string) => string,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const slices = data.slices ?? [];
  const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
  if (slices.length === 0 || total <= 0) return null;

  const semanticColor = (key: string | undefined, idx: number): string => {
    switch (key) {
      case 'pass':
        return theme.ok;
      case 'warn':
        return theme.warn;
      case 'fail':
        return theme.danger;
      case 'nodata':
        return theme.lineStrong;
      default:
        return seriesColor(theme, idx);
    }
  };

  const pieData = slices.map((s, idx) => ({
    name: resolveSliceLabel(s.key, s.label) || String(idx + 1),
    value: Math.max(0, s.value),
    unit: s.unit || data.unit,
    itemStyle: { color: semanticColor(s.key, idx) },
  }));

  return {
    needsSankey: false,
    height: compact ? 190 : 228,
    summaryText: `${slices.length} slices, total ${formatNumber(total)}`,
    option: {
      animation: exportMode ? false : undefined,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'item',
        formatter: (raw: unknown) => {
          const item = raw as { name?: string; value?: number; percent?: number; data?: { unit?: string } };
          const formatted = formatMetricValue(item.value ?? 0, item.data?.unit);
          const pct = Math.round((item.percent ?? 0) * 10) / 10;
          return `${safeRichText(item.name || '')}\n${safeRichText(formatted)} (${pct}%)`;
        },
      },
      legend: {
        bottom: 0,
        left: 'center',
        type: 'scroll',
        itemWidth: 10,
        itemHeight: 10,
        textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: exportMode ? 12 : 11 },
      },
      series: [
        {
          type: 'pie',
          radius: donut ? ['52%', '74%'] : ['0%', '72%'],
          center: ['50%', '43%'],
          avoidLabelOverlap: true,
          padAngle: donut ? 2 : 0,
          itemStyle: {
            borderRadius: donut ? 4 : 2,
            borderColor: theme.panel,
            borderWidth: 1.5,
          },
          label: { show: false },
          labelLine: { show: false },
          emphasis: {
            scale: true,
            scaleSize: 4,
          },
          data: pieData,
        },
      ],
    },
  };
}

function buildHeatmapOption(
  data: ChartBlockData,
  theme: ChartTheme,
  timezone: string | undefined,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const pts = data.points ?? [];
  if (pts.length === 0) return null;

  const xs: string[] = [];
  const ys: string[] = [];
  for (const p of pts) {
    const xKey = String(p.x);
    const yKey = String(p.y);
    if (!xs.includes(xKey)) xs.push(xKey);
    if (!ys.includes(yKey)) ys.push(yKey);
  }
  const xIndex = new Map(xs.map((x, idx) => [x, idx]));
  const yIndex = new Map(ys.map((y, idx) => [y, idx]));
  const formatX = (value: string) => data.time_x && Number.isFinite(Number(value))
    ? formatTimePoint(Number(value), timezone, Number(xs.at(-1)) - Number(xs[0]) > 20 * 3_600_000)
    : value;

  const vals: number[] = [];
  const matrixData: [number, number, number][] = [];
  for (const p of pts) {
    if (typeof p.value !== 'number' || !Number.isFinite(p.value)) continue;
    const val = p.value;
    vals.push(val);
    matrixData.push([xIndex.get(String(p.x)) ?? 0, yIndex.get(String(p.y)) ?? 0, val]);
  }
  if (matrixData.length === 0) return null;
  const minVal = Math.min(...vals);
  const maxVal = Math.max(...vals, minVal + 1e-6);

  return {
    needsSankey: false,
    height: Math.max(compact ? 185 : 220, Math.min(360, ys.length * 26 + 70)),
    summaryText: `${xs.length} × ${ys.length} heatmap`,
    option: {
      animation: exportMode ? false : undefined,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'item',
        formatter: (raw: unknown) => {
          const item = raw as { value?: [number, number, number] };
          const [xi, yi, val] = item.value ?? [0, 0, 0];
          const formatted = formatMetricValue(val, data.unit);
          return `${safeRichText(formatX(xs[xi] ?? ''))} · ${safeRichText(ys[yi] ?? '')}\n${safeRichText(formatted)}`;
        },
      },
      grid: {
        top: 12,
        right: 16,
        bottom: 42,
        left: 10,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'category',
        data: xs,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: { color: theme.dim, fontFamily: theme.fontMono, fontSize: exportMode ? 12 : 10, hideOverlap: true, formatter: formatX },
      },
      yAxis: {
        type: 'category',
        data: ys,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: { color: theme.muted, fontFamily: theme.fontSans, fontSize: exportMode ? 12 : 11, width: 100, overflow: 'truncate' },
      },
      visualMap: {
        min: minVal,
        max: maxVal,
        orient: 'horizontal',
        left: 'center',
        bottom: 0,
        itemWidth: 10,
        itemHeight: 96,
        text: [formatMetricValue(maxVal, data.unit), formatMetricValue(minVal, data.unit)],
        textStyle: { color: theme.dim, fontFamily: theme.fontMono, fontSize: exportMode ? 11 : 10 },
        inRange: {
          color: data.palette === 'heat' ? [theme.panel2, theme.accent] : [theme.panel2, theme.accent, theme.warn, theme.danger],
        },
      },
      series: [
        {
          type: 'heatmap',
          data: matrixData,
          itemStyle: {
            borderColor: theme.bg,
            borderWidth: 1.5,
            borderRadius: 2,
          },
          emphasis: {
            itemStyle: {
              borderColor: theme.text,
              borderWidth: 1,
            },
          },
        },
      ],
    },
  };
}

function buildGaugeOption(
  data: ChartBlockData,
  kind: 'gauge' | 'progress',
  theme: ChartTheme,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const field = data.field;
  if (!field || field.state !== 'ok' || typeof field.value !== 'number') return null;

  const raw = field.value;
  const unit = field.unit || data.unit;
  const pct = Math.max(0, Math.min(100, unit === 'ratio' ? raw * 100 : raw));
  const threshold = resolveThreshold(data);
  const thrPct = threshold === null ? null : unit === 'ratio' ? threshold * 100 : threshold;

  let toneColor = theme.ok;
  if (thrPct !== null) {
    if (pct >= thrPct) toneColor = theme.danger;
    else if (pct >= thrPct * 0.8) toneColor = theme.warn;
  } else {
    toneColor = data.palette === 'capacity' ? theme.ok : theme.accent;
  }

  const formattedVal = formatMetricValue(raw, unit);
  const startAngle = kind === 'progress' ? 180 : 210;
  const endAngle = kind === 'progress' ? 0 : -30;

  return {
    needsSankey: false,
    height: compact ? 165 : 196,
    summaryText: formattedVal,
    option: {
      animation: exportMode ? false : undefined,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'item',
        formatter: () => safeRichText(formattedVal),
      },
      series: [
        {
          type: 'gauge',
          startAngle,
          endAngle,
          min: 0,
          max: 100,
          center: ['50%', kind === 'progress' ? '68%' : '56%'],
          radius: kind === 'progress' ? '92%' : '86%',
          progress: {
            show: true,
            width: 12,
            roundCap: true,
            itemStyle: { color: toneColor },
          },
          axisLine: {
            roundCap: true,
            lineStyle: { width: 12, color: [[1, theme.panel2]] },
          },
          pointer: { show: false },
          axisTick: { show: false },
          splitLine: { show: false },
          axisLabel: { show: false },
          title: { show: false },
          detail: {
            valueAnimation: !exportMode,
            offsetCenter: [0, kind === 'progress' ? '-12%' : '4%'],
            fontSize: exportMode ? 24 : 22,
            fontWeight: 600,
            fontFamily: theme.fontMono,
            color: theme.text,
            formatter: () => safeRichText(formattedVal),
          },
          data: [{ value: pct }],
        },
      ],
    },
  };
}

function buildScatterOption(
  data: ChartBlockData,
  theme: ChartTheme,
  timezone: string | undefined,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const pts = data.points ?? [];
  if (pts.length === 0) return null;

  const numericX = pts.every((p) => typeof p.x === 'number' && Number.isFinite(p.x));
  const numericY = pts.every((p) => typeof p.y === 'number' && Number.isFinite(p.y));
  const timeX = numericX && pts.some((p) => (p.x as number) > 1e11);

  const grouped = new Map<string, typeof pts>();
  for (const p of pts) {
    const key = p.series || 'points';
    const list = grouped.get(key) ?? [];
    list.push(p);
    grouped.set(key, list);
  }
  const seriesEntries = [...grouped.entries()];
  const showLegend = seriesEntries.length > 1;
  const maxWeight = Math.max(
    1,
    ...pts.map((p) => (typeof p.value === 'number' && p.value > 0 ? p.value : 1)),
  );

  return {
    needsSankey: false,
    height: compact ? 190 : 236,
    summaryText: `${pts.length} points across ${seriesEntries.length} series`,
    option: {
      animation: exportMode ? false : undefined,
      color: theme.series,
      tooltip: {
        ...baseTooltip(theme),
        trigger: 'item',
        formatter: (raw: unknown) => {
          const item = raw as { seriesName?: string; value?: [string | number, string | number, string?] };
          const [xv, yv, label] = item.value ?? ['', ''];
          const xText =
            timeX && typeof xv === 'number'
              ? formatClock(new Date(xv).toISOString(), timezone, true)
              : String(xv);
          const yText = typeof yv === 'number' ? formatMetricValue(yv, data.unit) : String(yv);
          const head = label ? `${safeRichText(label)}\n` : showLegend && item.seriesName ? `${safeRichText(item.seriesName)}\n` : '';
          return `${head}${safeRichText(xText)}, ${safeRichText(yText)}`;
        },
      },
      legend: showLegend
        ? {
            top: 0,
            left: 0,
            type: 'scroll',
            itemWidth: 10,
            itemHeight: 10,
            textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: 11 },
          }
        : undefined,
      grid: {
        top: showLegend ? 32 : 16,
        right: 16,
        bottom: 24,
        left: 10,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: numericX ? (timeX ? 'time' : 'value') : 'category',
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { lineStyle: { color: theme.lineStrong } },
        splitLine: { lineStyle: { color: theme.gridLine ?? theme.panel2, type: exportMode ? 'solid' : 'dashed' } },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: exportMode ? 12 : 10,
          hideOverlap: true,
          formatter: timeX
            ? (val: number) => safeRichText(formatTimePoint(val, timezone, true))
            : undefined,
        },
      },
      yAxis: {
        type: numericY ? 'value' : 'category',
        minInterval: numericY ? valueAxisInterval(data.unit) : undefined,
        axisLine: { show: false },
        axisTick: { show: false },
        splitLine: { lineStyle: { color: theme.gridLine ?? theme.panel2, type: exportMode ? 'solid' : 'dashed' } },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: exportMode ? 12 : 10,
          formatter: numericY
            ? (val: number) => safeRichText(formatMetricValue(val, data.unit))
            : undefined,
        },
      },
      series: seriesEntries.map(([name, group], idx) => ({
        name,
        type: 'scatter',
        itemStyle: { color: seriesColor(theme, idx), opacity: 0.85 },
        symbolSize: (val: unknown) => {
          const tuple = val as [unknown, unknown, unknown, number?];
          const w = tuple?.[3];
          if (typeof w !== 'number' || w <= 0) return 8;
          return 6 + Math.round((w / maxWeight) * 14);
        },
        data: group.map((p) => [p.x, p.y, p.label ?? '', p.value ?? 0]),
      })),
    },
  };
}

function buildSankeyOption(
  data: ChartBlockData,
  theme: ChartTheme,
  compact?: boolean,
  exportMode = false,
): CompiledChartOption | null {
  const rawLinks = data.links ?? [];
  if (rawLinks.length === 0) return null;

  const nodeNames = new Set<string>(data.nodes ?? []);
  // Deduplicate edges and prevent cycles so ECharts sankey layout remains DAG-safe.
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
    itemStyle: { color: seriesColor(theme, idx), borderColor: theme.line },
  }));

  return {
    needsSankey: true,
    height: Math.max(compact ? 200 : 248, Math.min(380, nodes.length * 24 + 40)),
    summaryText: `${nodes.length} nodes, ${links.length} flows`,
    option: {
      animation: exportMode ? false : undefined,
      tooltip: {
        ...baseTooltip(theme),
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
            color: theme.muted,
            fontFamily: theme.fontSans,
            fontSize: 11,
          },
          data: nodes,
          links,
        },
      ],
    },
  };
}

function containsFunction(value: unknown): boolean {
  return typeof value === 'function'
    || (typeof value === 'object' && value !== null && Object.values(value).some(containsFunction));
}

export function compileChartOption(
  data: ChartBlockData,
  theme: ChartTheme,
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
      return buildBarOption(data, Boolean(data.stack), theme, opts.compact, opts.exportMode);
    case 'stacked_bar':
      return buildBarOption(data, true, theme, opts.compact, opts.exportMode);
    case 'pie':
      return buildPieOption(data, false, theme, opts.resolveSliceLabel, opts.compact, opts.exportMode);
    case 'donut':
      return buildPieOption(data, true, theme, opts.resolveSliceLabel, opts.compact, opts.exportMode);
    case 'heatmap':
      return buildHeatmapOption(data, theme, opts.timezone, opts.compact, opts.exportMode);
    case 'gauge':
    case 'progress':
      return buildGaugeOption(data, kind, theme, opts.compact, opts.exportMode);
    case 'scatter':
      return buildScatterOption(data, theme, opts.timezone, opts.compact, opts.exportMode);
    case 'sankey':
      return buildSankeyOption(data, theme, opts.compact, opts.exportMode);
    default:
      return null;
  }
}
