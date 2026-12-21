import { formatNumber, formatPercent } from '../../../../lib/format';
import type { ChartTheme } from '../../../../ui/chart/theme';
import { formatMetricValue, formatScaledValue, formatUnitLabel } from '../../format';
import type { ChartBlockData, ChartKind } from '../../types';
import { pickScale, type ReportChartTheme } from './reportChartTheme';
import {
  type CompiledChartOption,
  type CompileChartOpts,
  safeRichText,
  labelVisualLength,
  isEpochMsValues,
  sortHeatmapBuckets,
  isPercentWaterlineChart,
  middleEllipsis,
  resolveReportTheme,
  formatTimePoint,
  baseTooltip,
  resolveThreshold,
  valueAxisInterval,
  resolveBarSemanticColor,
  resolveThresholdLabel,
} from './chartOptionUtils';
import { buildLineOrAreaOption } from './buildLineOption';

export {
  type ChartAnnotation,
  type ChartSeriesExt,
  type ChartBlockDataExt,
  type ChartDegradedInfo,
  type CompiledChartOption,
  type LineSeriesVisual,
  type ChartCompileLabels,
  NARROW_CHART_WIDTH,
  type CompileChartOpts,
  labelVisualLength,
  isEpochMsValues,
  parseBucketOrder,
  sortHeatmapBuckets,
  isPercentWaterlineChart,
  middleEllipsis,
  safeExploreUrl,
  inferStepMs,
  insertGapNulls,
  resolveQueryWindow,
  resolveBarSemanticColor,
  resolveLineSeriesVisuals,
} from './chartOptionUtils';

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
