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
}

export interface CompileChartOpts {
  timezone?: string;
  compact?: boolean;
  resolveSliceLabel: (key?: string, fallback?: string) => string;
  hiddenSeries?: ReadonlySet<string>;
  externalLegend?: boolean;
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

/** Computes consistent colors, line styles, axis assignments, and cleaned names for line/area series. */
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
    const color =
      data.palette === 'signals'
        ? (isLeftSignal ? warmPalette[peers % warmPalette.length] : coolPalette[peers % coolPalette.length])
        : data.palette === 'capacity'
          ? capPalette[idx % capPalette.length]
          : seriesColor(theme, idx);
    const dash: 'solid' | 'dashed' | 'dotted' = data.palette === 'signals' ? dashCycle[peers % dashCycle.length] : 'solid';

    let name = cleanSeriesLabel(s.label, s.labels, sUnit, idx);
    const count = usedNames.get(name) ?? 0;
    usedNames.set(name, count + 1);
    if (count > 0) name = `${name} #${count + 1}`;

    let lastValue: number | null = null;
    for (let i = s.points.length - 1; i >= 0; i -= 1) {
      const v = s.points[i]?.[1];
      if (typeof v === 'number' && Number.isFinite(v)) {
        lastValue = v;
        break;
      }
    }

    return { index: idx, name, axis, unit: sUnit, color, dash, lastValue };
  });
}

function buildLineOrAreaOption(
  data: ChartBlockData,
  filled: boolean,
  theme: ChartTheme,
  opts: Pick<CompileChartOpts, 'timezone' | 'compact' | 'hiddenSeries' | 'externalLegend'>,
): CompiledChartOption | null {
  const series = data.series ?? [];
  const validValues: number[] = [];
  const timestamps: number[] = [];
  for (const s of series) {
    for (const [ts, v] of s.points) {
      timestamps.push(ts);
      if (v !== null && Number.isFinite(v)) validValues.push(v);
    }
  }
  if (series.length === 0 || validValues.length === 0 || timestamps.length === 0) return null;

  const { timezone, compact, hiddenSeries, externalLegend } = opts;
  const visuals = resolveLineSeriesVisuals(data, theme);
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
              fontSize: 10,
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
        width: 1.8,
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
            opacity: filled ? 0.22 : 0.08,
          }
        : undefined,
      emphasis: { focus: 'series' as const },
      markLine,
      markArea,
      data: s.points.map(([ts, v]) => [ts, v]),
    };
  });

  const valueAxis = (axisUnit: string | undefined, color: string, right = false) => ({
    type: 'value' as const,
    position: right ? 'right' as const : 'left' as const,
    name: axisUnits ? formatUnitLabel(axisUnit) || undefined : undefined,
    nameTextStyle: { color, fontFamily: theme.fontMono, fontSize: 10 },
    splitNumber: 4,
    minInterval: valueAxisInterval(axisUnit),
    axisLine: { show: false },
    axisTick: { show: false },
    splitLine: { show: !right, lineStyle: { color: theme.panel2, type: 'dashed' as const } },
    axisLabel: {
      color,
      fontFamily: theme.fontMono,
      fontSize: 10,
      formatter: (val: number) => safeRichText(formatMetricValue(val, axisUnit)),
    },
  });

  return {
    needsSankey: false,
    height: compact ? 184 : 238,
    summaryText: `${series.length} series, ${validValues.length} samples`,
    option: {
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
              textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: 11 },
            }
          : undefined,
      grid: {
        top: externalLegend ? (axisUnits ? 28 : 14) : axisUnits ? 48 : showLegend ? 32 : 14,
        right: axisUnits ? 12 : 14,
        bottom: 22,
        left: 10,
        containLabel: true,
      },
      xAxis: {
        type: 'time',
        boundaryGap: false,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { lineStyle: { color: theme.lineStrong } },
        splitLine: { show: false },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: 10,
          hideOverlap: true,
          formatter: (val: number) => safeRichText(formatTimePoint(val, timezone, includeDate)),
        },
      },
      yAxis: axisUnits
        ? [valueAxis(axisUnits[0], theme.danger), valueAxis(axisUnits[1], theme.accent, true)]
        : valueAxis(unit, theme.dim),
      series: echartsSeries,
    },
  };
}

function buildBarOption(
  data: ChartBlockData,
  stacked: boolean,
  theme: ChartTheme,
  compact?: boolean,
): CompiledChartOption | null {
  const rows = data.categories ?? [];
  if (rows.length === 0) return null;

  const labels: string[] = [];
  const labelKeys = new Map<string, string>();
  const seriesNames: string[] = [];
  const matrix = new Map<string, Map<string, number>>();
  for (const r of rows) {
    if (!labels.includes(r.label)) labels.push(r.label);
    if (r.key) labelKeys.set(r.label, r.key);
    const sName = r.series || 'value';
    if (!seriesNames.includes(sName)) seriesNames.push(sName);
    const g = matrix.get(r.label) ?? new Map<string, number>();
    g.set(sName, (g.get(sName) ?? 0) + r.value);
    matrix.set(r.label, g);
  }

  const unit = data.unit || rows[0]?.unit;
  const horizontal = data.orientation === 'horizontal' || labels.length > 8;
  const highlightIds = new Set(data.highlight?.ids ?? []);
  const thresholdVal = resolveThreshold(data);
  const showLegend = seriesNames.length > 1;

  const catAxis = {
    type: 'category' as const,
    data: labels,
    inverse: horizontal,
    axisLine: { lineStyle: { color: theme.line } },
    axisTick: { show: false },
    axisLabel: {
      color: theme.muted,
      fontFamily: theme.fontSans,
      fontSize: 11,
      width: horizontal ? 116 : 86,
      overflow: 'truncate' as const,
      hideOverlap: !horizontal,
    },
  };
  const valAxis = {
    type: 'value' as const,
    splitNumber: 4,
    minInterval: valueAxisInterval(unit),
    axisLine: { show: false },
    axisTick: { show: false },
    splitLine: { lineStyle: { color: theme.panel2, type: 'dashed' as const } },
    axisLabel: {
      color: theme.dim,
      fontFamily: theme.fontMono,
      fontSize: 10,
      formatter: (val: number) => safeRichText(formatMetricValue(val, unit)),
    },
  };

  const echartsSeries = seriesNames.map((sName, idx) => {
    const color = data.palette === 'rank' ? theme.accent : seriesColor(theme, idx);
    return {
      name: sName,
      type: 'bar' as const,
      stack: stacked ? 'total' : undefined,
      barMaxWidth: 26,
      itemStyle: {
        color,
        borderRadius: stacked ? 0 : horizontal ? [0, 3, 3, 0] : [3, 3, 0, 0],
      },
      markLine:
        idx === 0 && thresholdVal !== null
          ? {
              silent: true,
              symbol: 'none',
              lineStyle: { color: theme.warn, type: 'dashed' as const, width: 1.2 },
              data: [horizontal ? { xAxis: thresholdVal } : { yAxis: thresholdVal }],
            }
          : undefined,
      data: labels.map((label) => {
        const v = matrix.get(label)?.get(sName) ?? 0;
        const key = labelKeys.get(label) || label;
        const isHl = highlightIds.has(key) || highlightIds.has(label);
        if (!isHl) return v;
        return {
          value: v,
          itemStyle: {
            color: theme.accent,
            borderColor: theme.text,
            borderWidth: 1,
          },
        };
      }),
    };
  });

  const dynHeight = horizontal
    ? Math.max(compact ? 175 : 210, Math.min(380, labels.length * 28 + (showLegend ? 56 : 34)))
    : compact
      ? 185
      : 228;

  return {
    needsSankey: false,
    height: dynHeight,
    summaryText: `${labels.length} categories`,
    option: {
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
            textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: 11 },
          }
        : undefined,
      grid: {
        top: showLegend ? 32 : 14,
        right: 16,
        bottom: 18,
        left: 10,
        containLabel: true,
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
        textStyle: { color: theme.muted, fontFamily: theme.fontSans, fontSize: 11 },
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
        containLabel: true,
      },
      xAxis: {
        type: 'category',
        data: xs,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: { color: theme.dim, fontFamily: theme.fontMono, fontSize: 10, hideOverlap: true, formatter: formatX },
      },
      yAxis: {
        type: 'category',
        data: ys,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        splitArea: { show: false },
        axisLabel: { color: theme.muted, fontFamily: theme.fontSans, fontSize: 11, width: 100, overflow: 'truncate' },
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
        textStyle: { color: theme.dim, fontFamily: theme.fontMono, fontSize: 10 },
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
            valueAnimation: true,
            offsetCenter: [0, kind === 'progress' ? '-12%' : '4%'],
            fontSize: 22,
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
        containLabel: true,
      },
      xAxis: {
        type: numericX ? (timeX ? 'time' : 'value') : 'category',
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { lineStyle: { color: theme.lineStrong } },
        splitLine: { lineStyle: { color: theme.panel2, type: 'dashed' } },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: 10,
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
        splitLine: { lineStyle: { color: theme.panel2, type: 'dashed' } },
        axisLabel: {
          color: theme.dim,
          fontFamily: theme.fontMono,
          fontSize: 10,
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
      return buildBarOption(data, Boolean(data.stack), theme, opts.compact);
    case 'stacked_bar':
      return buildBarOption(data, true, theme, opts.compact);
    case 'pie':
      return buildPieOption(data, false, theme, opts.resolveSliceLabel, opts.compact);
    case 'donut':
      return buildPieOption(data, true, theme, opts.resolveSliceLabel, opts.compact);
    case 'heatmap':
      return buildHeatmapOption(data, theme, opts.timezone, opts.compact);
    case 'gauge':
    case 'progress':
      return buildGaugeOption(data, kind, theme, opts.compact);
    case 'scatter':
      return buildScatterOption(data, theme, opts.timezone, opts.compact);
    case 'sankey':
      return buildSankeyOption(data, theme, opts.compact);
    default:
      return null;
  }
}
