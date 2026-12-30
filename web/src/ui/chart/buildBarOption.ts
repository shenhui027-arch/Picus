import type { ChartBlockData, ChartCategory } from './chartData';
import {
  type CompiledChartOption,
  type CompileChartOpts,
  baseTooltip,
  isPercentWaterlineChart,
  labelVisualLength,
  middleEllipsis,
  resolveBarSemanticColor,
  resolveReportTheme,
  resolveThreshold,
  resolveThresholdLabel,
  safeRichText,
  valueAxisInterval,
} from './chartOptionUtils';
import { formatMetricValue, formatScaledValue, formatUnitLabel } from './metricFormat';
import { pickScale, type ReportChartTheme } from './reportChartTheme';
import type { ChartTheme } from './theme';

interface BarCell {
  value: number;
  rows: number[];
  semantic?: string;
}

// Group the plotted value and its original rows together, preserving first-seen axis order.
export function groupBars(rows: ChartCategory[], stacked: boolean) {
  const matrix = new Map<string, Map<string, BarCell>>();
  const labelKeys = new Map<string, string>();
  const seriesRowSemantics = new Map<string, Set<string>>();
  for (const [index, row] of rows.entries()) {
    if (row.key) labelKeys.set(row.label, row.key);
    const name = row.series || 'value';
    const semantics = seriesRowSemantics.get(name) ?? new Set<string>();
    semantics.add(row.semantic ?? '');
    seriesRowSemantics.set(name, semantics);

    const group = matrix.get(row.label) ?? new Map<string, BarCell>();
    const cell: BarCell = group.get(name) ?? { value: 0, rows: [] };
    cell.value += row.value;
    cell.rows.push(index);
    if (row.semantic) cell.semantic = row.semantic;
    group.set(name, cell);
    matrix.set(row.label, group);
  }

  const seriesNames = [...seriesRowSemantics.keys()];
  const seriesSemantic = new Map<string, string>();
  if (seriesNames.length > 1) {
    for (const [name, semantics] of seriesRowSemantics) {
      if (semantics.size !== 1) continue;
      const [only] = semantics;
      if (only) seriesSemantic.set(name, only);
    }
  }
  const allValues: number[] = [];
  let sparse = false;
  for (const group of matrix.values()) {
    if (group.size < seriesNames.length) sparse = true;
    let sum = 0;
    for (const cell of group.values()) {
      if (stacked) sum += cell.value;
      else allValues.push(cell.value);
    }
    if (stacked) allValues.push(sum);
  }
  // A static plot has no tooltip. Name the slots whose absence and zero height look identical.
  const slotNote = (label: string) => {
    if (!sparse) return '';
    const group = matrix.get(label);
    return seriesNames.flatMap(name => {
      const value = group?.get(name)?.value;
      return value == null || value === 0 ? [`${middleEllipsis(name, 12)}: ${value ?? '—'}`] : [];
    }).join(' · ');
  };
  return { labels: [...matrix.keys()], labelKeys, seriesNames, seriesSemantic, matrix, allValues, sparse, slotNote };
}

export function buildBarOption(
  data: ChartBlockData,
  stacked: boolean,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const rows = data.categories ?? [];
  if (rows.length === 0) return null;

  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = opts.exportMode || rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const { compact, narrow, labels: compileLabels } = opts;

  const { labels, labelKeys, seriesNames, seriesSemantic, matrix, allValues, sparse, slotNote } = groupBars(rows, stacked);
  const cellAt = (series: number, index: number) => matrix.get(labels[index])?.get(seriesNames[series]);
  const unit = data.unit || rows[0]?.unit || '';
  const scale = pickScale(allValues, unit);
  const barValue = (raw: unknown) => {
    const { seriesIndex, dataIndex, value } = raw as {
      seriesIndex?: number; dataIndex?: number; value?: number | { value?: number } | null;
    };
    return seriesIndex != null && dataIndex != null ? cellAt(seriesIndex, dataIndex)?.value
      : typeof value === 'number' ? value : value?.value;
  };
  const valueText = (raw: unknown) => {
    const num = barValue(raw);
    return num == null ? '—' : safeRichText(formatScaledValue(num, scale, true));
  };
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
  const barMaxWidth = horizontal ? (isSlide ? 22 : 16) : 32;
  const barsPerGroup = stacked ? 1 : seriesNames.length;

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
      formatter: (val: string) => {
        const label = middleEllipsis(val, horizontal ? 28 : rotateLabels ? 18 : 16);
        const note = isStatic && slotNote(val);
        return safeRichText(note ? `${label}\n${note}` : label);
      },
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
      // Let ECharts share the actual category band between visible stacks, including on resize.
      barMaxWidth,
      barMinWidth: '0%',
      showBackground: isPercentFixed,
      backgroundStyle: isPercentFixed
        ? { color: rt.colors.grid, borderRadius: 0 }
        : undefined,
      // A zero-height bar has no hit area. Its label remains attached to the real mark.
      label: directLabeledSingle || (sparse && !isStatic)
        ? {
            show: true,
            position: horizontal ? ('right' as const) : ('top' as const),
            distance: 6,
            color: rt.colors.text,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
            fontWeight: 600,
            formatter: directLabeledSingle ? valueText : (raw: unknown) => barValue(raw) === 0 ? '0' : '',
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
        const cell = matrix.get(label)?.get(sName);
        if (!cell) return null;
        const v = cell.value;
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
          const cellSemColor = resolveBarSemanticColor(cell.semantic, rt);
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

  const rowHeight = Math.max(30, barsPerGroup * (barMaxWidth + 6));
  const dynHeight = horizontal
    ? Math.max(108, Math.min(380, labels.length * rowHeight + (showLegend ? 52 : 28)))
    : (compact ? 196 : 220) + (rotateLabels ? 20 : 0);

  return {
    sourceRows: (series, index) => cellAt(series, index)?.rows.slice() ?? [],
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
                const item = entry as { seriesName?: string };
                const prefix = showLegend && item.seriesName ? `${safeRichText(item.seriesName)}: ` : '';
                return prefix + valueText(item);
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
