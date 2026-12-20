import { BarChart3, ChevronDown, ChevronUp, HelpCircle, Table2 } from 'lucide-react';
import { useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { IconButton } from '../IconButton';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { Tooltip } from '../Tooltip';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import {
  areaLinearGradient,
  axisCrossPointer,
  baseTooltipOption,
  buildTooltipHtml,
  contrastInk,
  estimateMaxLabelWidth,
  formatOffsetMs,
  formatStatValue,
  resolveCategoryColor,
  resolveToneColor,
  resolveToneSoft,
  useChartHost,
} from './chartUtils';
import type { EChartsCoreOption } from './echartsCore';
import { useChartPick } from './useChartPick';

export { ChartSkeleton, type ChartSkeletonVariant } from './ChartSkeleton';
export {
  KpiSparkCard,
  MetricGauge,
  type GaugeBand,
  type KpiDelta,
  type KpiSparkCardProps,
  type KpiVisualSlot,
  type MetricGaugeProps,
} from './KpiSparkCard';
export {
  FunnelChart,
  HierarchyTreemapChart,
  RadarCompareChart,
  type FunnelChartProps,
  type FunnelStage,
  type HierarchyNode,
  type HierarchyTreemapChartProps,
  type RadarCompareChartProps,
  type RadarDimension,
  type RadarSeries,
} from './AdvancedCharts';

/** Shared wrapper adding Chart <-> Data Table switching, hint popover icon, and optional collapse. */
export function InteractiveChartFrame({
  title,
  hint,
  extra,
  showTableToggle = true,
  collapsible = false,
  defaultCollapsed = false,
  table,
  renderTable,
  children,
  className = '',
}: {
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  collapsible?: boolean;
  defaultCollapsed?: boolean;
  table?: ReactNode;
  renderTable?: () => ReactNode;
  children: ReactNode;
  className?: string;
}) {
  const { t } = useTranslation('ui');
  const [view, setView] = useState<'chart' | 'table'>('chart');
  const [collapsed, setCollapsed] = useState(defaultCollapsed);
  const hasTable = Boolean(renderTable || table);
  const hasToolbar = Boolean(title || hint || extra || (showTableToggle && hasTable) || collapsible);
  const hintLabel = typeof hint === 'string' ? hint : t('chart.interactionHint');

  return (
    <div className={`min-w-0 ${className}`}>
      {hasToolbar && (
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            {title && <span className="truncate text-xs font-medium text-muted">{title}</span>}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {!collapsed && extra}
            {!collapsed && hint && (
              <Tooltip content={hint}>
                <button
                  type="button"
                  aria-label={hintLabel}
                  className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-dim transition-colors hover:text-fg"
                >
                  <HelpCircle size={13} aria-hidden />
                </button>
              </Tooltip>
            )}
            {showTableToggle && hasTable && !collapsed && (
              <Tooltip content={t(view === 'chart' ? 'chart.tableView' : 'chart.chartView')}>
                <IconButton
                  size="sm"
                  label={t('chart.toggleView')}
                  aria-pressed={view === 'table'}
                  onClick={() => setView(v => (v === 'chart' ? 'table' : 'chart'))}
                >
                  {view === 'chart' ? <Table2 size={14} aria-hidden /> : <BarChart3 size={14} aria-hidden />}
                </IconButton>
              </Tooltip>
            )}
            {collapsible && (
              <IconButton
                size="sm"
                label={t(collapsed ? 'chart.expand' : 'chart.collapse')}
                aria-expanded={!collapsed}
                onClick={() => setCollapsed(v => !v)}
              >
                {collapsed ? <ChevronDown size={14} aria-hidden /> : <ChevronUp size={14} aria-hidden />}
              </IconButton>
            )}
          </div>
        </div>
      )}
      {!collapsed && (view === 'table' && hasTable ? (renderTable ? renderTable() : table) : children)}
    </div>
  );
}

export type TrendAggregate = 'sum' | 'avg' | 'last' | 'none' | 'values';

// Preserve source precision alongside units from display formatters (e.g. 1.2k vs 1234).
function selectionValue(value: number | null | undefined, format?: (v: number) => string): string {
  if (value == null || !Number.isFinite(value)) return '—';
  const raw = String(value);
  const label = format?.(value);
  if (!label) return raw;
  return label.startsWith(raw) && !/[\d.,]/.test(label[raw.length] ?? '') ? label : `${label} (${raw})`;
}

export interface TrendSeries {
  name: string;
  data: (number | null)[];
  type: 'line' | 'bar';
  stack?: string;
  yAxisIndex?: 0 | 1;
  tone?: Tone;
  color?: string;
  dashed?: boolean;
  area?: boolean;
  smooth?: number | boolean;
  barMaxWidth?: number;
  showSymbol?: boolean;
  symbolSize?: number;
  lineWidth?: number;
  z?: number;
  markLineValue?: number;
  markLineLabel?: string;
  /** Only aggregate when the metric declares a valid reduction. Otherwise preserve samples. */
  aggregate?: TrendAggregate;
}

export interface TrendRibbon {
  name: string;
  lower: (number | null)[];
  upper: (number | null)[];
  tone?: Tone;
  color?: string;
  opacity?: number;
  yAxisIndex?: 0 | 1;
}

export interface TrendAxisOption {
  name?: string;
  minInterval?: number;
  max?: number | ((value: { max: number; min: number }) => number);
  formatLabel?: (value: number) => string;
}

export interface TrendMarkArea {
  fromIndex: number;
  toIndex: number;
  label?: string;
  tone?: Tone;
}

export interface TrendMarkLine {
  value?: number;
  xIndex?: number;
  label?: string;
  tone?: Tone;
  color?: string;
  dashed?: boolean;
  yAxisIndex?: 0 | 1;
}

export function resolveTrendAggregate(series: Pick<TrendSeries, 'type' | 'yAxisIndex' | 'aggregate'>): TrendAggregate {
  return series.aggregate ?? 'values';
}

export function aggregateTrendRange(
  series: Pick<TrendSeries, 'type' | 'yAxisIndex' | 'data' | 'aggregate'>,
  lo: number,
  hi: number,
): { mode: TrendAggregate; value: number | null } {
  const mode = resolveTrendAggregate(series);
  if (mode === 'none' || mode === 'values') return { mode, value: null };
  let sum = 0;
  let count = 0;
  let last: number | null = null;
  for (let i = lo; i <= hi; i++) {
    const v = series.data[i];
    if (typeof v === 'number' && Number.isFinite(v)) {
      sum += v;
      count += 1;
      last = v;
    }
  }
  if (count === 0) return { mode, value: null };
  if (mode === 'avg') return { mode, value: sum / count };
  if (mode === 'last') return { mode, value: last };
  return { mode, value: sum };
}

function hasFiniteData(values: (number | null | undefined)[]): boolean {
  return values.some(v => typeof v === 'number' && Number.isFinite(v));
}

function effectiveStackKey(s: TrendSeries, stackMode: 'none' | 'stacked' | 'percent'): string | undefined {
  if (s.stack) return s.stack;
  if (stackMode === 'none') return undefined;
  if ((s.yAxisIndex ?? 0) === 1) return undefined;
  return `__auto_${s.type}_${s.yAxisIndex ?? 0}`;
}

function stackShare(value: number | null | undefined, total: number) {
  return value != null && Number.isFinite(value) && total > 0 ? Number((value / total * 100).toFixed(2)) : null;
}

function stackShareText(value: number | null | undefined, total: number) {
  const percent = stackShare(value, total);
  return percent == null ? '—' : `${percent}% (${value}/${total})`;
}

/** Interactive multi-series line/bar combo chart with gradients, 100% stacking, quantile ribbons, syncGroup, and Ask Picus brushing. */
export function TrendComboChart({
  sourceKey,
  dates,
  selectionLabels = dates,
  series,
  ribbons,
  yAxis,
  markAreas,
  markLines,
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  legend = true,
  boundaryGap,
  areaGradient = true,
  stackMode = 'none',
  showTableToggle = true,
  enableBrush = true,
  syncGroup,
  rangeActionLabel,
  onRangeSelect,
  onPointClick,
  emptyText,
}: {
  sourceKey: string;
  dates: string[];
  /** Original category identities when the axis uses abbreviated labels. */
  selectionLabels?: string[];
  series: TrendSeries[];
  ribbons?: TrendRibbon[];
  yAxis?: [TrendAxisOption] | [TrendAxisOption, TrendAxisOption];
  markAreas?: TrendMarkArea[];
  markLines?: TrendMarkLine[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  legend?: boolean;
  boundaryGap?: boolean;
  areaGradient?: boolean;
  stackMode?: 'none' | 'stacked' | 'percent';
  showTableToggle?: boolean;
  enableBrush?: boolean;
  syncGroup?: string;
  rangeActionLabel?: string;
  onRangeSelect?: (fromDate: string, toDate: string) => void;
  onPointClick?: (date: string, index: number, seriesIndex: number) => void;
  emptyText?: string;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme } = useChartHost(paletteKey);
  const pick = useChartPick(`trend:${sourceKey}`);
  const yAxisRef = useRef(yAxis);
  yAxisRef.current = yAxis;
  const leftAxisName = yAxis?.[0]?.name;
  const leftAxisMinInterval = yAxis?.[0]?.minInterval;
  const leftAxisMaxVal = typeof yAxis?.[0]?.max === 'number' ? yAxis[0].max : undefined;
  const leftAxisHasMaxFn = typeof yAxis?.[0]?.max === 'function';
  const leftAxisHasFmt = Boolean(yAxis?.[0]?.formatLabel);
  const rightAxisName = yAxis?.[1]?.name;
  const rightAxisMinInterval = yAxis?.[1]?.minInterval;
  const rightAxisMaxVal = typeof yAxis?.[1]?.max === 'number' ? yAxis[1].max : undefined;
  const rightAxisHasMaxFn = typeof yAxis?.[1]?.max === 'function';
  const rightAxisHasFmt = Boolean(yAxis?.[1]?.formatLabel);
  const stableLeftAxis = useMemo<TrendAxisOption>(
    () => ({
      name: leftAxisName,
      minInterval: leftAxisMinInterval,
      max: leftAxisHasMaxFn
        ? (val: { max: number; min: number }) => {
            const fn = yAxisRef.current?.[0]?.max;
            return typeof fn === 'function' ? fn(val) : val.max;
          }
        : leftAxisMaxVal,
      formatLabel: leftAxisHasFmt
        ? (v: number) => yAxisRef.current?.[0]?.formatLabel?.(v) ?? formatStatValue(v)
        : undefined,
    }),
    [leftAxisHasFmt, leftAxisHasMaxFn, leftAxisMaxVal, leftAxisMinInterval, leftAxisName],
  );
  const stableRightAxis = useMemo<TrendAxisOption>(
    () => ({
      name: rightAxisName,
      minInterval: rightAxisMinInterval,
      max: rightAxisHasMaxFn
        ? (val: { max: number; min: number }) => {
            const fn = yAxisRef.current?.[1]?.max;
            return typeof fn === 'function' ? fn(val) : val.max;
          }
        : rightAxisMaxVal,
      formatLabel: rightAxisHasFmt
        ? (v: number) => yAxisRef.current?.[1]?.formatLabel?.(v) ?? formatStatValue(v)
        : undefined,
    }),
    [rightAxisHasFmt, rightAxisHasMaxFn, rightAxisMaxVal, rightAxisMinInterval, rightAxisName],
  );

  const hasSecondAxis = useMemo(() => {
    const seriesHas = series.some(s => s.yAxisIndex === 1 && hasFiniteData(s.data));
    const ribbonHas = Boolean(ribbons?.some(r => r.yAxisIndex === 1 && (hasFiniteData(r.lower) || hasFiniteData(r.upper))));
    return seriesHas || ribbonHas;
  }, [ribbons, series]);

  const hasBars = useMemo(() => series.some(s => s.type === 'bar'), [series]);
  const categories = useMemo(() => dates.map((_, i) => i), [dates]);

  const stackedPercentTotals = useMemo(() => {
    if (stackMode !== 'percent') return null;
    const totals = new Map<string, number[]>();
    series.forEach(s => {
      const key = effectiveStackKey(s, stackMode);
      if (!key) return;
      let bucket = totals.get(key);
      if (!bucket) {
        bucket = Array.from({ length: dates.length }, () => 0);
        totals.set(key, bucket);
      }
      for (let i = 0; i < dates.length; i++) {
        const v = s.data[i];
        // A missing segment makes the denominator unknown for the whole column.
        bucket[i] += typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : NaN;
      }
    });
    return totals;
  }, [dates.length, series, stackMode]);

  const timeSelection = useMemo(() => {
    if (!pick.enabled || dates.length === 0) return undefined;
    const ranges: [number, number][] = [];
    for (const item of pick.items) {
      if (!item.range || !item.pointKeys?.length) continue;
      const [a, b] = item.range;
      if (item.pointKeys.every((key, i) => selectionLabels[a + i] === key)) ranges.push([a, b]);
    }
    return {
      categories,
      ranges,
      dragOnly: Boolean(onPointClick),
      onClear: pick.clear,
      onSelect(fromIdx: number, toIdx: number, append: boolean) {
        const a = Math.max(0, Math.min(dates.length - 1, Math.round(fromIdx)));
        const b = Math.max(0, Math.min(dates.length - 1, Math.round(toIdx)));
        const lo = Math.min(a, b);
        const hi = Math.max(a, b);
        const pointKeys = dates.slice(lo, hi + 1).map((date, i) => selectionLabels[lo + i] ?? date);
        const fromLabel = pointKeys[0];
        const toLabel = pointKeys[pointKeys.length - 1];
        const summary = series
          .map(s => {
            const agg = aggregateTrendRange(s, lo, hi);
            if (agg.mode === 'none') return null;
            const totals = stackedPercentTotals?.get(effectiveStackKey(s, stackMode) ?? '');
            if (agg.mode === 'values' || totals) {
              const values = pointKeys.map((key, i) => {
                const value = s.data[lo + i];
                const text = totals ? stackShareText(value, totals[lo + i])
                  : selectionValue(value, yAxisRef.current?.[s.yAxisIndex ?? 0]?.formatLabel);
                return lo === hi ? text : `${key}=${text}`;
              });
              return `${s.name}: ${values.join(', ')}`;
            }
            const suffix = agg.mode === 'avg' ? ` (${t('chart.avg')})` : agg.mode === 'last' ? ` (${t('chart.last')})` : '';
            return `${s.name}: ${selectionValue(agg.value, yAxisRef.current?.[s.yAxisIndex ?? 0]?.formatLabel)}${suffix}`;
          })
          .filter((part): part is string => Boolean(part))
          .join(' · ');
        const action =
          onRangeSelect && rangeActionLabel
            ? { label: rangeActionLabel, run: () => onRangeSelect(dates[lo], dates[hi]) }
            : undefined;
        pick.select(
          {
            key: JSON.stringify(pointKeys),
            pointKeys,
            label: lo === hi ? `${ariaLabel} · ${fromLabel}` : `${ariaLabel} · ${fromLabel}–${toLabel}`,
            detail: summary,
            range: [lo, hi],
          },
          append,
          action,
        );
      },
    };
  }, [ariaLabel, categories, dates, onPointClick, onRangeSelect, pick, rangeActionLabel, selectionLabels, series, stackMode, stackedPercentTotals, t]);

  const option = useMemo<EChartsCoreOption>(() => {
    const useBoundaryGap = boundaryGap ?? hasBars;
    const gridColor = theme.gridLine ?? theme.line;

    // Identify the topmost visible positive bar in each stack per X index so only the cap rounds.
    const topBarIndexByStack = new Map<string, number[]>();
    series.forEach((s, sIdx) => {
      if (s.type !== 'bar') return;
      const stackKey = effectiveStackKey(s, stackMode);
      if (!stackKey) return;
      let tops = topBarIndexByStack.get(stackKey);
      if (!tops) {
        tops = Array.from({ length: dates.length }, () => -1);
        topBarIndexByStack.set(stackKey, tops);
      }
      for (let i = 0; i < dates.length; i++) {
        const v = s.data[i];
        if (typeof v === 'number' && Number.isFinite(v) && v > 0) tops[i] = sIdx;
      }
    });

    const ecSeries: Record<string, unknown>[] = [];
    const ribbonMeta = new Map<string, TrendRibbon>();

    // Render quantile ribbons behind primary lines using base + band stacking.
    ribbons?.forEach((ribbon, rIdx) => {
      const color = ribbon.color ?? resolveToneColor(theme, ribbon.tone ?? 'info', rIdx);
      const stackId = `__ribbon_${rIdx}`;
      const baseData: (number | null)[] = [];
      const bandData: (number | null)[] = [];
      for (let i = 0; i < dates.length; i++) {
        const lo = ribbon.lower[i];
        const hi = ribbon.upper[i];
        if (
          typeof lo !== 'number' ||
          typeof hi !== 'number' ||
          !Number.isFinite(lo) ||
          !Number.isFinite(hi) ||
          hi < lo
        ) {
          // Null both base and band together so gaps disconnect cleanly.
          baseData.push(null);
          bandData.push(null);
        } else {
          baseData.push(lo);
          bandData.push(hi - lo);
        }
      }
      const baseName = `${stackId}_base`;
      ribbonMeta.set(ribbon.name, ribbon);
      ecSeries.push(
        {
          name: baseName,
          type: 'line',
          yAxisIndex: ribbon.yAxisIndex === 1 && hasSecondAxis ? 1 : 0,
          stack: stackId,
          data: baseData,
          showSymbol: false,
          silent: true,
          connectNulls: false,
          lineStyle: { opacity: 0 },
          areaStyle: { opacity: 0 },
          tooltip: { show: false },
          legendHoverLink: false,
          z: 1,
        },
        {
          name: ribbon.name,
          type: 'line',
          yAxisIndex: ribbon.yAxisIndex === 1 && hasSecondAxis ? 1 : 0,
          stack: stackId,
          data: bandData,
          showSymbol: false,
          connectNulls: false,
          smooth: 0.22,
          itemStyle: { color },
          lineStyle: { color, width: 1, opacity: 0.32 },
          areaStyle: { color, opacity: ribbon.opacity ?? 0.16 },
          z: 1,
        },
      );
    });

    const primarySeriesLookup = new Map<string, { series: TrendSeries; color: string; isPercent: boolean }>();

    series.forEach((s, idx) => {
      const color = s.color ?? resolveToneColor(theme, s.tone, idx);
      const stackKey = effectiveStackKey(s, stackMode);
      const isPercent = Boolean(stackMode === 'percent' && stackKey && stackedPercentTotals?.has(stackKey));
      const yIdx: 0 | 1 = s.yAxisIndex === 1 && hasSecondAxis ? 1 : 0;

      const resolvedData = s.data.map((v, i) => {
        if (v === null || v === undefined || !Number.isFinite(v)) return null;
        if (isPercent) {
          const total = stackedPercentTotals?.get(stackKey!)?.[i] ?? 0;
          return stackShare(v, total);
        }
        return v;
      });

      primarySeriesLookup.set(s.name, { series: s, color, isPercent });

      const base: Record<string, unknown> = {
        name: s.name,
        type: s.type,
        yAxisIndex: yIdx,
        itemStyle: s.type === 'bar' ? { color, borderRadius: stackKey ? 0 : [3, 3, 0, 0] } : { color },
      };

      if (s.type === 'bar' && stackKey) {
        const tops = topBarIndexByStack.get(stackKey);
        base.data = resolvedData.map((val, i) => {
          if (val === null) return null;
          const isTop = tops?.[i] === idx;
          return isTop ? { value: val, itemStyle: { color, borderRadius: [3, 3, 0, 0] } } : val;
        });
      } else {
        base.data = resolvedData;
      }

      if (stackKey) base.stack = stackKey;
      if (s.z !== undefined) base.z = s.z;
      if (s.type === 'line') {
        base.smooth = s.smooth ?? 0.22;
        base.showSymbol = s.showSymbol ?? dates.length <= 14;
        base.symbolSize = s.symbolSize ?? 5;
        base.connectNulls = false;
        base.lineStyle = {
          width: s.lineWidth ?? 2,
          color,
          ...(s.dashed ? { type: [5, 4] } : {}),
        };
        const wantArea = Boolean(s.area || (stackMode !== 'none' && stackKey));
        if (wantArea) {
          base.areaStyle = areaGradient
            ? { color: areaLinearGradient(color, stackMode !== 'none' ? 0.28 : 0.22, stackMode !== 'none' ? 0.06 : 0.02) }
            : { color, opacity: 0.13 };
        }
      } else {
        base.barMaxWidth = s.barMaxWidth ?? 18;
      }

      const lineEntries: Record<string, unknown>[] = [];
      if (s.markLineValue !== undefined) {
        lineEntries.push({
          yAxis: s.markLineValue,
          lineStyle: { color: theme.warn, type: 'dashed', width: 1.2 },
          label: { show: Boolean(s.markLineLabel), formatter: s.markLineLabel ?? '', color: theme.warn, fontSize: 10, position: 'insideEndTop' },
        });
      }
      if (idx === 0 && markLines?.length) {
        for (const ml of markLines) {
          const mlColor = ml.color ?? resolveToneColor(theme, ml.tone ?? 'warn');
          if (ml.xIndex !== undefined) {
            const xVal = dates[Math.max(0, Math.min(dates.length - 1, ml.xIndex))];
            lineEntries.push({
              xAxis: xVal,
              lineStyle: { color: mlColor, type: ml.dashed === false ? 'solid' : 'dashed', width: 1.2 },
              label: { show: Boolean(ml.label), formatter: ml.label ?? '', color: mlColor, fontSize: 10, position: 'insideEndTop' },
            });
          } else if (ml.value !== undefined) {
            lineEntries.push({
              yAxis: ml.value,
              lineStyle: { color: mlColor, type: ml.dashed === false ? 'solid' : 'dashed', width: 1.2 },
              label: { show: Boolean(ml.label), formatter: ml.label ?? '', color: mlColor, fontSize: 10, position: 'insideEndTop' },
            });
          }
        }
      }
      if (lineEntries.length > 0) {
        base.markLine = { silent: true, symbol: 'none', data: lineEntries };
      }

      if (idx === 0 && markAreas?.length) {
        base.markArea = {
          silent: true,
          data: markAreas.map(area => [
            {
              name: area.label ?? '',
              xAxis: dates[Math.max(0, Math.min(dates.length - 1, area.fromIndex))],
              itemStyle: { color: resolveToneColor(theme, area.tone ?? 'bad'), opacity: 0.1 },
              label: { show: Boolean(area.label), color: theme.muted, fontSize: 10, position: 'insideTop' },
            },
            { xAxis: dates[Math.max(0, Math.min(dates.length - 1, area.toIndex))] },
          ]),
        };
      }
      ecSeries.push(base);
    });

    const leftAxis = stableLeftAxis;
    const rightAxis = stableRightAxis;
    const yAxes: Record<string, unknown>[] = [
      {
        type: 'value',
        name: stackMode === 'percent' ? leftAxis.name ?? '%' : leftAxis.name,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'left', padding: [0, 0, 2, -4] },
        min: stackMode === 'percent' ? 0 : undefined,
        max: stackMode === 'percent' ? 100 : leftAxis.max,
        ...(leftAxis.minInterval !== undefined ? { minInterval: leftAxis.minInterval } : {}),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: {
          color: theme.dim,
          fontSize: 11,
          formatter: stackMode === 'percent' ? (v: number) => `${Math.round(v)}%` : leftAxis.formatLabel,
        },
        splitLine: { lineStyle: { color: gridColor, type: 'dashed' } },
      },
    ];
    if (hasSecondAxis) {
      yAxes.push({
        type: 'value',
        name: rightAxis.name,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'right', padding: [0, -4, 2, 0] },
        max: rightAxis.max,
        ...(rightAxis.minInterval !== undefined ? { minInterval: rightAxis.minInterval } : {}),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, formatter: rightAxis.formatLabel },
        splitLine: { show: false },
      });
    }

    const legendNames = [
      ...(ribbons?.map(r => r.name) ?? []),
      ...series.map(s => s.name),
    ];

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'axis',
        axisPointer: axisCrossPointer(theme),
        formatter: (params: unknown) => {
          const list = Array.isArray(params) ? params : [params];
          const first = list[0] as { dataIndex?: number; axisValueLabel?: string } | undefined;
          const idx = first?.dataIndex ?? -1;
          const heading = selectionLabels[idx] ?? first?.axisValueLabel ?? dates[idx] ?? '';
          const rows: { color?: string; label: string; value: string; muted?: boolean }[] = [];

          for (const entry of list) {
            const item = entry as { seriesName?: string; color?: string };
            const name = item.seriesName ?? '';
            if (name.startsWith('__ribbon_') && name.endsWith('_base')) continue;
            const ribbon = ribbonMeta.get(name);
            if (ribbon) {
              const lo = ribbon.lower[idx];
              const hi = ribbon.upper[idx];
              const ok = typeof lo === 'number' && typeof hi === 'number' && Number.isFinite(lo) && Number.isFinite(hi);
              rows.push({
                color: ribbon.color ?? resolveToneColor(theme, ribbon.tone ?? 'info'),
                label: name,
                value: ok ? `${formatStatValue(lo)} – ${formatStatValue(hi)}` : t('chart.missing'),
                muted: !ok,
              });
              continue;
            }
            const meta = primarySeriesLookup.get(name);
            if (!meta) continue;
            const raw = meta.series.data[idx];
            if (raw === null || raw === undefined || !Number.isFinite(raw)) {
              rows.push({ color: meta.color, label: name, value: t('chart.missing'), muted: true });
            } else if (meta.isPercent) {
              const stackKey = effectiveStackKey(meta.series, stackMode);
              const total = stackKey ? stackedPercentTotals?.get(stackKey)?.[idx] ?? 0 : 0;
              rows.push({
                color: meta.color,
                label: name,
                value: stackShareText(raw, total),
              });
            } else {
              const axisFormatter = meta.series.yAxisIndex === 1
                ? yAxisRef.current?.[1]?.formatLabel
                : yAxisRef.current?.[0]?.formatLabel;
              rows.push({
                color: meta.color,
                label: name,
                value: axisFormatter ? axisFormatter(raw) : formatStatValue(raw),
              });
            }
          }
          return buildTooltipHtml(theme, heading, rows);
        },
      }),
      ...(legend
        ? {
            legend: {
              bottom: 0,
              data: legendNames,
              itemWidth: 12,
              itemHeight: 8,
              itemGap: 14,
              textStyle: { color: theme.muted, fontSize: 11 },
            },
          }
        : {}),
      grid: {
        top: leftAxis.name || (hasSecondAxis && rightAxis.name) ? 28 : 14,
        left: 10,
        right: hasSecondAxis ? 10 : 14,
        bottom: legend ? 34 : 14,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'category',
        data: dates,
        boundaryGap: useBoundaryGap,
        axisLine: { lineStyle: { color: gridColor } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, hideOverlap: true },
      },
      yAxis: yAxes,
      series: ecSeries,
    };
  }, [areaGradient, boundaryGap, dates, hasBars, hasSecondAxis, legend, markAreas, markLines, ribbons, selectionLabels, series, stackMode, stackedPercentTotals, stableLeftAxis, stableRightAxis, t, theme]);

  const renderTable = dates.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>#</Th>
            {series.map(s => (
              <Th key={s.name} align="right">{s.name}</Th>
            ))}
            {ribbons?.map(r => (
              <Th key={r.name} align="right">{r.name}</Th>
            ))}
          </tr>
        </THead>
        <TBody>
          {dates.map((date, rowIdx) => (
            <Tr key={`${date}-${rowIdx}`}>
              <Td className="whitespace-nowrap font-mono text-muted">{selectionLabels[rowIdx] ?? date}</Td>
              {series.map(s => {
                const raw = s.data[rowIdx];
                const stackKey = effectiveStackKey(s, stackMode);
                if (stackMode === 'percent' && stackKey && stackedPercentTotals?.has(stackKey) && typeof raw === 'number' && Number.isFinite(raw)) {
                  const total = stackedPercentTotals.get(stackKey)![rowIdx] ?? 0;
                  return <Td key={s.name} align="right" className="tabular-nums">{stackShareText(raw, total)}</Td>;
                }
                return <Td key={s.name} align="right" className="tabular-nums">{formatStatValue(raw)}</Td>;
              })}
              {ribbons?.map(r => {
                const lo = r.lower[rowIdx];
                const hi = r.upper[rowIdx];
                const ok = typeof lo === 'number' && typeof hi === 'number' && Number.isFinite(lo) && Number.isFinite(hi);
                return (
                  <Td key={r.name} align="right" className="tabular-nums text-muted">
                    {ok ? `${formatStatValue(lo)} – ${formatStatValue(hi)}` : '—'}
                  </Td>
                );
              })}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (dates.length === 0) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (enableBrush && pick.enabled ? t('chart.brushHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={height}
          ariaLabel={ariaLabel}
          syncGroup={syncGroup}
          skeletonVariant="line"
          timeSelection={enableBrush ? timeSelection : undefined}
          onMark={enableBrush && !onPointClick ? undefined : (seriesIndex, dataIndex, _dataType, shift) => {
            const date = dates[dataIndex];
            if (date === undefined) return;
            const ribbonCount = (ribbons?.length ?? 0) * 2;
            const logicalSeriesIdx = Math.max(0, seriesIndex - ribbonCount);
            if (!shift && onPointClick) {
              onPointClick(date, dataIndex, logicalSeriesIdx);
              return;
            }
            timeSelection?.onSelect(dataIndex, dataIndex, shift);
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface HorizontalBarSeries {
  name: string;
  tone?: Tone;
  color?: string;
}

export interface HorizontalBarItem {
  key: string;
  label: string;
  value?: number;
  values?: number[];
  tone?: Tone;
  color?: string;
  detail?: string;
}

/** Interactive horizontal bar / stacked horizontal bar chart with narrow-viewport label protection and Ask Picus. */
export function HorizontalBarChart({
  sourceKey,
  items,
  stackedSeries,
  height,
  ariaLabel,
  unit = '',
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onItemClick,
}: {
  sourceKey: string;
  items: HorizontalBarItem[];
  stackedSeries?: HorizontalBarSeries[];
  height?: number;
  ariaLabel: string;
  unit?: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onItemClick?: (key: string, index: number) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`bar:${sourceKey}`);
  const stackedSig = stackedSeries?.map(s => `${s.name}\0${s.tone ?? ''}\0${s.color ?? ''}`).join('\x01') ?? '';
  const stableStackedSeries = useMemo<HorizontalBarSeries[] | undefined>(() => {
    if (!stackedSig) return undefined;
    return stackedSig.split('\x01').map(entry => {
      const [name, tone, color] = entry.split('\0');
      return {
        name,
        ...(tone ? { tone: tone as Tone } : {}),
        ...(color ? { color } : {}),
      };
    });
  }, [stackedSig]);
  const computedHeight = height ?? Math.max(150, Math.min(340, items.length * 28 + (stableStackedSeries ? 48 : 24)));

  const option = useMemo<EChartsCoreOption>(() => {
    const reversed = [...items].reverse();
    const isStacked = Boolean(stableStackedSeries?.length);
    const gridColor = theme.gridLine ?? theme.line;
    const isNarrow = containerWidth > 0 && containerWidth < 460;

    const labelWidth = isNarrow
      ? Math.max(64, Math.min(96, Math.floor(containerWidth * 0.28)))
      : estimateMaxLabelWidth(items.map(i => i.label), 72, 136);

    const rightLabelSamples = isStacked
      ? []
      : items.map(i => `${formatStatValue(i.value)}${unit ? ` ${unit}` : ''}`);
    const rightPad = isStacked ? 14 : estimateMaxLabelWidth(rightLabelSamples, 36, isNarrow ? 64 : 92);

    const hasDecimals = isStacked
      ? items.some(item => item.values?.some(v => typeof v === 'number' && !Number.isInteger(v)))
      : items.some(item => typeof item.value === 'number' && !Number.isInteger(item.value));

    // Round only the rightmost non-zero segment per item in stacked horizontal bars.
    const rightmostByRow = reversed.map(item => {
      if (!isStacked) return -1;
      for (let s = stableStackedSeries!.length - 1; s >= 0; s--) {
        if ((item.values?.[s] ?? 0) > 0) return s;
      }
      return -1;
    });

    const ecSeries = isStacked
      ? stableStackedSeries!.map((seg, segIdx) => {
          const color = resolveCategoryColor(theme, seg.tone, seg.color, segIdx);
          return {
            name: seg.name,
            type: 'bar',
            stack: 'total',
            barMaxWidth: 16,
            data: reversed.map((item, rowIdx) => {
              const val = item.values?.[segIdx] ?? null;
              const isEnd = rightmostByRow[rowIdx] === segIdx;
              return isEnd ? { value: val, itemStyle: { color, borderRadius: [0, 3, 3, 0] } } : val;
            }),
            itemStyle: { color },
          };
        })
      : [
          {
            name: unit || ariaLabel,
            type: 'bar',
            barMaxWidth: 16,
            data: reversed.map((item, revIdx) => ({
              value: item.value ?? null,
              itemStyle: {
                color: item.color ?? (item.tone ? resolveToneColor(theme, item.tone, revIdx) : theme.accent),
                borderRadius: [0, 3, 3, 0],
              },
            })),
            label: {
              show: true,
              position: 'right',
              color: theme.text,
              fontSize: 11,
              fontFamily: theme.fontMono,
              formatter: (params: { value?: unknown }) =>
                `${formatStatValue(typeof params.value === 'number' ? params.value : null)}${unit ? ` ${unit}` : ''}`,
            },
          },
        ];

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'axis',
        axisPointer: { type: 'shadow', shadowStyle: { color: theme.panel2, opacity: 0.35 } },
        formatter: (params: unknown) => {
          const list = Array.isArray(params) ? params : [params];
          const first = list[0] as { dataIndex?: number } | undefined;
          const item = reversed[first?.dataIndex ?? -1];
          if (!item) return '';
          const rows = isStacked
            ? stableStackedSeries!.map((seg, segIdx) => ({
                color: resolveCategoryColor(theme, seg.tone, seg.color, segIdx),
                label: seg.name,
                value: formatStatValue(item.values?.[segIdx]),
              }))
            : [{
                color: item.color ?? (item.tone ? resolveToneColor(theme, item.tone) : theme.accent),
                label: unit || ariaLabel,
                value: `${formatStatValue(item.value)}${unit ? ` ${unit}` : ''}`,
              }];
          return buildTooltipHtml(theme, item.label, item.detail ? [...rows, { label: '', value: item.detail, muted: true }] : rows);
        },
      }),
      ...(isStacked
        ? {
            legend: {
              bottom: 0,
              itemWidth: 10,
              itemHeight: 8,
              itemGap: 12,
              textStyle: { color: theme.muted, fontSize: 11 },
            },
          }
        : {}),
      grid: {
        top: 6,
        left: 8,
        right: rightPad,
        bottom: isStacked ? 32 : 8,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'value',
        ...(hasDecimals ? {} : { minInterval: 1 }),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { show: isStacked, color: theme.dim, fontSize: 10 },
        splitLine: { lineStyle: { color: gridColor, type: 'dashed' } },
      },
      yAxis: {
        type: 'category',
        data: reversed.map(item => item.label),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: labelWidth, overflow: 'truncate' },
      },
      series: ecSeries,
    };
  }, [ariaLabel, containerWidth, items, stableStackedSeries, theme, unit]);

  const renderTable = items.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            {stableStackedSeries?.length ? (
              stableStackedSeries.map(seg => <Th key={seg.name} align="right">{seg.name}</Th>)
            ) : (
              <Th align="right">{unit || '#'}</Th>
            )}
          </tr>
        </THead>
        <TBody>
          {items.map(item => (
            <Tr key={item.key} onClick={onItemClick ? () => onItemClick(item.key, items.indexOf(item)) : undefined}>
              <Td className="max-w-[200px] truncate">{item.label}</Td>
              {stableStackedSeries?.length ? (
                stableStackedSeries.map((seg, i) => (
                  <Td key={seg.name} align="right" className="tabular-nums">{formatStatValue(item.values?.[i])}</Td>
                ))
              ) : (
                <Td align="right" className="tabular-nums">{formatStatValue(item.value)}</Td>
              )}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (items.length === 0) {
    return (
      <div ref={hostRef} className="flex min-h-[140px] items-center justify-center px-3 text-center text-xs text-dim">
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (onItemClick && pick.enabled ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={computedHeight}
          syncGroup={syncGroup}
          skeletonVariant="bar"
          className={onItemClick || pick.enabled ? 'cursor-pointer' : undefined}
          ariaLabel={ariaLabel}
          onMark={(_seriesIdx, revIndex, _dataType, shift) => {
            const origIdx = items.length - 1 - revIndex;
            const item = items[origIdx];
            if (!item) return;
            if (!shift && onItemClick) {
              onItemClick(item.key, origIdx);
              return;
            }
            if (pick.enabled) {
              const metric = stackedSeries?.length
                ? stackedSeries.map((seg, i) => `${seg.name}: ${selectionValue(item.values?.[i])}`).join(' · ')
                : `${selectionValue(item.value)}${unit ? ` ${unit}` : ''}`;
              const detail = [metric, item.detail].filter(Boolean).join(' · ');
              pick.select({ key: item.key, label: `${ariaLabel} · ${item.label}`, detail }, shift);
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface BubblePoint {
  key: string;
  label: string;
  x: number;
  y: number;
  size?: number;
  tone?: Tone;
  detail?: string;
}

export interface ScatterThreshold {
  value: number;
  label: string;
  tone?: Tone;
}

export interface QuadrantLabels {
  topLeft?: string;
  topRight?: string;
  bottomLeft?: string;
  bottomRight?: string;
}

export interface QuadrantTones {
  topLeft?: Tone;
  topRight?: Tone;
  bottomLeft?: Tone;
  bottomRight?: Tone;
}

interface QuadrantConfig {
  xThreshold: number;
  yThreshold: number;
  labels?: QuadrantLabels;
  tones?: QuadrantTones;
}

function niceAxisCeiling(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 1;
  const exp = Math.floor(Math.log10(value));
  const base = 10 ** exp;
  const norm = value / base;
  const mult =
    norm <= 1 ? 1 : norm <= 1.2 ? 1.2 : norm <= 1.5 ? 1.5 : norm <= 2 ? 2
    : norm <= 2.5 ? 2.5 : norm <= 3 ? 3 : norm <= 4 ? 4 : norm <= 5 ? 5
    : norm <= 6 ? 6 : norm <= 8 ? 8 : 10;
  return Number((mult * base).toPrecision(10));
}

/** Interactive 2D bubble/scatter plot with drag-box selection for Ask Picus, thresholds, and table toggle. */
export function BubbleScatterChart({
  sourceKey,
  points,
  xName,
  yName,
  xLog = false,
  xThresholds,
  yThresholds,
  xFormat,
  yFormat,
  yMax,
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onPointClick,
  quadrant,
}: {
  sourceKey: string;
  points: BubblePoint[];
  xName: string;
  yName: string;
  xLog?: boolean;
  xThresholds?: ScatterThreshold[];
  yThresholds?: ScatterThreshold[];
  xFormat?: (value: number) => string;
  yFormat?: (value: number) => string;
  yMax?: number;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onPointClick?: (key: string) => void;
  quadrant?: QuadrantConfig;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme } = useChartHost(paletteKey);
  const pick = useChartPick(`scatter:${sourceKey}`);
  const validPoints = useMemo(
    () => points.filter(p => Number.isFinite(p.x) && Number.isFinite(p.y) && (!xLog || p.x > 0)),
    [points, xLog],
  );
  const maxSize = useMemo(
    () => Math.max(1, ...validPoints.map(p => (typeof p.size === 'number' && Number.isFinite(p.size) && p.size > 0 ? p.size : 1))),
    [validPoints],
  );
  const validQuadrant = useMemo(
    () =>
      quadrant &&
      Number.isFinite(quadrant.xThreshold) &&
      Number.isFinite(quadrant.yThreshold) &&
      (!xLog || quadrant.xThreshold > 0)
        ? quadrant
        : undefined,
    [quadrant, xLog],
  );

  const scatterSelection = useMemo(() => {
    if (!pick.enabled || validPoints.length === 0) return undefined;
    const keySet = new Set(pick.items.flatMap(item => item.pointKeys ?? []));
    const indices = validPoints.flatMap((p, idx) => (keySet.has(p.key) ? [idx] : []));
    return {
      points: validPoints.map(p => ({ x: p.x, y: p.y })),
      indices,
      onClear: pick.clear,
      onSelect(rows: number[], append: boolean) {
        const picked = rows.map(r => validPoints[r]).filter(Boolean);
        if (!picked.length) return;
        const pointKeys = picked.map(p => p.key).sort();
        // Keep the exact coordinates even when the tooltip rounds or abbreviates them.
        const detail = picked.map(p => {
          const name = p.key === p.label ? p.label : `${p.label} [${p.key}]`;
          return [name, `${xName}=${selectionValue(p.x, xFormat)}`, `${yName}=${selectionValue(p.y, yFormat)}`, p.detail].filter(Boolean).join(' · ');
        }).join('\n');
        pick.select({
          key: JSON.stringify(pointKeys),
          pointKeys,
          label: `${ariaLabel} · ${picked.length === 1 ? picked[0].label : picked.length}`,
          detail,
        }, append);
      },
    };
  }, [ariaLabel, pick, validPoints, xFormat, xName, yFormat, yName]);

  const quadrantName = (p: BubblePoint): string => {
    if (!validQuadrant) return '';
    const right = p.x >= validQuadrant.xThreshold;
    const top = p.y >= validQuadrant.yThreshold;
    if (top && right) return validQuadrant.labels?.topRight ?? '';
    if (top && !right) return validQuadrant.labels?.topLeft ?? '';
    if (!top && right) return validQuadrant.labels?.bottomRight ?? '';
    return validQuadrant.labels?.bottomLeft ?? '';
  };

  const option = useMemo<EChartsCoreOption>(() => {
    const gridColor = theme.gridLine ?? theme.line;
    const grid = { top: 26, left: 10, right: 18, bottom: 24 };
    let symbolScale = 1;
    let axisBounds: { minX: number; maxX: number; minY: number; maxY: number } | null = null;
    let markAreaData: Record<string, unknown>[][] | null = null;
    if (validQuadrant && validPoints.length > 0) {
      const xs = validPoints.map(p => p.x).concat(validQuadrant.xThreshold);
      const ys = validPoints.map(p => p.y).concat(validQuadrant.yThreshold);
      const rawMinX = Math.min(...xs);
      const rawMaxX = Math.max(...xs);
      const rawMinY = Math.min(...ys);
      const rawMaxY = Math.max(...ys);
      const padX = Math.max((rawMaxX - rawMinX) * 0.12, Math.abs(validQuadrant.xThreshold) * 0.15, 1);
      const padY = Math.max((rawMaxY - rawMinY) * 0.14, Math.abs(validQuadrant.yThreshold) * 0.15, 1);
      const singlePoint = validPoints.length === 1;
      const minX = xLog
        ? 10 ** Math.floor(Math.log10(Math.max(1e-6, rawMinX * 0.8)))
        : rawMinX >= 0 ? 0 : -niceAxisCeiling(Math.abs(rawMinX - padX * 0.25));
      const maxX = xLog
        ? 10 ** Math.ceil(Math.log10(Math.max(1e-6, rawMaxX * (singlePoint ? 2 : 1.15))))
        : singlePoint
          ? niceAxisCeiling(Math.max(rawMaxX * 2, 1))
          : niceAxisCeiling(rawMaxX + padX);
      const minY = rawMinY >= 0 ? 0 : -niceAxisCeiling(Math.abs(rawMinY - padY * 0.5));
      const rawNiceY = niceAxisCeiling(rawMaxY + padY);
      const maxY = typeof yMax === 'number' && Number.isFinite(yMax) && rawMaxY <= yMax ? Math.min(yMax, rawNiceY) : rawNiceY;
      axisBounds = { minX, maxX, minY, maxY };

      const spanY = maxY - minY;
      // Repeated step counts form vertical stacks. Scale every symbol together, without
      // jittering its coordinates or distorting the relative token volumes.
      const plotHeight = Math.max(1, height - grid.top - grid.bottom - 20);
      const ordered = [...validPoints].sort((a, b) => a.x - b.x || a.y - b.y);
      for (let i = 1; i < ordered.length && spanY > 0; i++) {
        const a = ordered[i - 1];
        const b = ordered[i];
        if (a.x !== b.x || a.y === b.y) continue;
        const spacing = (b.y - a.y) * plotHeight / spanY;
        symbolScale = Math.min(symbolScale, Math.max(0.35, (spacing - 1) / 28));
      }
      const hideTopLabels = spanY > 0 && (maxY - validQuadrant.yThreshold) / spanY < 0.22;

      const qArea = (
        x0: number,
        x1: number,
        y0: number,
        y1: number,
        label: string | undefined,
        tone: Tone | undefined,
        position: string,
        hideLabel = false,
      ) => [
        {
          name: label ?? '',
          xAxis: x0,
          yAxis: y0,
          itemStyle: { color: resolveToneSoft(theme, tone ?? 'neutral'), opacity: 0.45 },
          label: {
            show: !hideLabel && Boolean(label),
            position,
            color: theme.muted,
            fontSize: 10,
            padding: [6, 8],
          },
        },
        { xAxis: x1, yAxis: y1 },
      ];

      markAreaData = [
        qArea(minX, validQuadrant.xThreshold, validQuadrant.yThreshold, maxY, validQuadrant.labels?.topLeft, validQuadrant.tones?.topLeft ?? 'warn', 'insideTopLeft', hideTopLabels),
        qArea(validQuadrant.xThreshold, maxX, validQuadrant.yThreshold, maxY, validQuadrant.labels?.topRight, validQuadrant.tones?.topRight ?? 'bad', 'insideTopRight', hideTopLabels),
        qArea(minX, validQuadrant.xThreshold, minY, validQuadrant.yThreshold, validQuadrant.labels?.bottomLeft, validQuadrant.tones?.bottomLeft ?? 'ok', 'insideBottomLeft'),
        qArea(validQuadrant.xThreshold, maxX, minY, validQuadrant.yThreshold, validQuadrant.labels?.bottomRight, validQuadrant.tones?.bottomRight ?? 'info', 'insideBottomRight'),
      ];
    }

    const markLineData: Record<string, unknown>[] = [];
    for (const th of yThresholds ?? []) {
      if (!Number.isFinite(th.value)) continue;
      const spanY = axisBounds ? axisBounds.maxY - axisBounds.minY : 0;
      const squeezeTop = axisBounds !== null && spanY > 0 && (axisBounds.maxY - th.value) / spanY < 0.22;
      markLineData.push({
        yAxis: th.value,
        lineStyle: { color: resolveToneColor(theme, th.tone ?? 'warn'), type: 'dashed', width: 1.2 },
        label: { formatter: th.label, color: resolveToneColor(theme, th.tone ?? 'warn'), fontSize: 10, position: squeezeTop ? 'insideEndBottom' : 'insideEndTop', distance: [6, 4], padding: [2, 4] },
      });
    }
    for (const th of xThresholds ?? []) {
      if (!Number.isFinite(th.value) || (xLog && th.value <= 0)) continue;
      markLineData.push({
        xAxis: th.value,
        lineStyle: { color: resolveToneColor(theme, th.tone ?? 'warn'), type: 'dashed', width: 1.2 },
        label: { formatter: th.label, color: resolveToneColor(theme, th.tone ?? 'warn'), fontSize: 10, position: 'insideEndTop', rotate: 0, distance: [4, 4], padding: [2, 4] },
      });
    }

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'item',
        axisPointer: axisCrossPointer(theme),
        formatter: (params: { dataIndex?: number }) => {
          const p = validPoints[params.dataIndex ?? -1];
          if (!p) return '';
          const fx = xFormat ? xFormat(p.x) : formatStatValue(p.x);
          const fy = yFormat ? yFormat(p.y) : formatStatValue(p.y);
          const rows: { color?: string; label: string; value: string; muted?: boolean }[] = [
            { label: xName, value: fx, color: resolveToneColor(theme, p.tone ?? 'accent') },
            { label: yName, value: fy },
          ];
          const q = quadrantName(p);
          if (q) rows.push({ label: t('chart.quadrant'), value: q });
          if (p.detail) rows.push({ label: '', value: p.detail, muted: true });
          return buildTooltipHtml(theme, p.label, rows);
        },
      }),
      grid: {
        ...grid,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: xLog ? 'log' : 'value',
        name: xName,
        nameLocation: 'middle',
        nameGap: 22,
        min: axisBounds?.minX,
        max: axisBounds?.maxX,
        nameTextStyle: { color: theme.dim, fontSize: 11 },
        axisLine: { lineStyle: { color: gridColor } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, formatter: xFormat },
        splitLine: { lineStyle: { color: gridColor, type: 'dashed' } },
      },
      yAxis: {
        type: 'value',
        name: yName,
        min: axisBounds?.minY,
        max: axisBounds?.maxY,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'left', padding: [0, 0, 2, -4] },
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, formatter: yFormat },
        splitLine: { lineStyle: { color: gridColor, type: 'dashed' } },
      },
      series: [
        {
          name: 'points',
          type: 'scatter',
          data: validPoints.map(p => {
            const sizeOk = typeof p.size === 'number' && Number.isFinite(p.size) && p.size > 0;
            return {
              value: [p.x, p.y],
              symbolSize: Math.max(6, symbolScale * (sizeOk ? 8 + Math.sqrt(p.size! / maxSize) * 20 : 10)),
              itemStyle: {
                color: resolveToneColor(theme, p.tone ?? 'accent'),
                opacity: 0.85,
                borderColor: theme.panel,
                borderWidth: 1,
              },
            };
          }),
          ...(markLineData.length ? { markLine: { silent: true, symbol: 'none', data: markLineData } } : {}),
          ...(markAreaData ? { markArea: { silent: true, data: markAreaData } } : {}),
        },
      ],
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [height, maxSize, validQuadrant, t, theme, validPoints, xFormat, xLog, xName, xThresholds, yFormat, yMax, yName, yThresholds]);

  function choosePoint(index: number, shift: boolean) {
    const point = validPoints[index];
    if (!point) return;
    if (!shift && onPointClick) return onPointClick(point.key);
    scatterSelection?.onSelect([index], shift);
  }

  const renderTable = validPoints.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            <Th align="right">{xName}</Th>
            <Th align="right">{yName}</Th>
            {validQuadrant && <Th>{t('chart.quadrant')}</Th>}
          </tr>
        </THead>
        <TBody>
          {validPoints.map((p, index) => (
            <Tr key={p.key}
              selected={scatterSelection?.indices.includes(index)}
              onClick={onPointClick || scatterSelection ? event => choosePoint(index, event.shiftKey) : undefined}
              onContextMenu={event => {
                if (!event.altKey || !scatterSelection?.indices.length) return;
                event.preventDefault();
                event.stopPropagation();
                scatterSelection.onClear();
              }}>
              <Td className="max-w-[200px] truncate">{p.label}</Td>
              <Td align="right" className="tabular-nums">{xFormat ? xFormat(p.x) : formatStatValue(p.x)}</Td>
              <Td align="right" className="tabular-nums">{yFormat ? yFormat(p.y) : formatStatValue(p.y)}</Td>
              {validQuadrant && <Td className="text-muted">{quadrantName(p) || '—'}</Td>}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (validPoints.length === 0) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (pick.enabled ? t('chart.brushHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={height}
          ariaLabel={ariaLabel}
          syncGroup={syncGroup}
          skeletonVariant="line"
          scatterSelection={scatterSelection}
          onMark={(_s, dataIndex, _dt, shift) => choosePoint(dataIndex, shift)}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface QuadrantScatterChartProps {
  sourceKey: string;
  points: BubblePoint[];
  xName: string;
  yName: string;
  xThreshold: number;
  yThreshold: number;
  xThresholdLabel?: string;
  yThresholdLabel?: string;
  quadrantLabels?: QuadrantLabels;
  quadrantTones?: QuadrantTones;
  xLog?: boolean;
  xFormat?: (value: number) => string;
  yFormat?: (value: number) => string;
  yMax?: number;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onPointClick?: (key: string) => void;
}

/** Four-quadrant scatter plot with corner tinted markAreas, threshold lines, brush selection, and drilldown. */
export function QuadrantScatterChart({
  xThreshold,
  yThreshold,
  xThresholdLabel,
  yThresholdLabel,
  quadrantLabels,
  quadrantTones,
  ...rest
}: QuadrantScatterChartProps) {
  const xLabel = xThresholdLabel ?? (rest.xFormat ? rest.xFormat(xThreshold) : formatStatValue(xThreshold));
  const yLabel = yThresholdLabel ?? (rest.yFormat ? rest.yFormat(yThreshold) : formatStatValue(yThreshold));
  const xThresholds = useMemo<ScatterThreshold[]>(
    () => [{ value: xThreshold, label: xLabel, tone: 'neutral' }],
    [xThreshold, xLabel],
  );
  const yThresholds = useMemo<ScatterThreshold[]>(
    () => [{ value: yThreshold, label: yLabel, tone: 'neutral' }],
    [yThreshold, yLabel],
  );
  const hasLabels = Boolean(quadrantLabels);
  const topLeftLabel = quadrantLabels?.topLeft;
  const topRightLabel = quadrantLabels?.topRight;
  const bottomLeftLabel = quadrantLabels?.bottomLeft;
  const bottomRightLabel = quadrantLabels?.bottomRight;
  const hasTones = Boolean(quadrantTones);
  const topLeftTone = quadrantTones?.topLeft;
  const topRightTone = quadrantTones?.topRight;
  const bottomLeftTone = quadrantTones?.bottomLeft;
  const bottomRightTone = quadrantTones?.bottomRight;
  const quadrant = useMemo<QuadrantConfig>(
    () => ({
      xThreshold,
      yThreshold,
      labels: hasLabels
        ? { topLeft: topLeftLabel, topRight: topRightLabel, bottomLeft: bottomLeftLabel, bottomRight: bottomRightLabel }
        : undefined,
      tones: hasTones
        ? { topLeft: topLeftTone, topRight: topRightTone, bottomLeft: bottomLeftTone, bottomRight: bottomRightTone }
        : undefined,
    }),
    [
      xThreshold,
      yThreshold,
      hasLabels,
      topLeftLabel,
      topRightLabel,
      bottomLeftLabel,
      bottomRightLabel,
      hasTones,
      topLeftTone,
      topRightTone,
      bottomLeftTone,
      bottomRightTone,
    ],
  );
  return (
    <BubbleScatterChart
      {...rest}
      xThresholds={xThresholds}
      yThresholds={yThresholds}
      quadrant={quadrant}
    />
  );
}

export interface HeatmapCell {
  x: number;
  y: number;
  status: 'ok' | 'warn' | 'bad' | 'neutral';
  label?: string;
  detail?: string;
}

/** Interactive discrete status matrix heatmap (e.g. Device x Check); does not bundle continuous visualMap. */
export function StatusHeatmapChart({
  sourceKey,
  xLabels,
  yLabels,
  cells,
  height,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  onCellClick,
}: {
  sourceKey: string;
  xLabels: string[];
  yLabels: string[];
  cells: HeatmapCell[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  onCellClick?: (x: number, y: number) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`heat:${sourceKey}`);
  const computedHeight = height ?? Math.max(160, Math.min(360, yLabels.length * 26 + 64));

  const option = useMemo<EChartsCoreOption>(() => {
    const colorOf = (status: HeatmapCell['status']) => resolveToneColor(theme, status);
    const isNarrow = containerWidth > 0 && containerWidth < 460;
    const yLabelWidth = isNarrow ? Math.max(58, Math.min(86, Math.floor(containerWidth * 0.25))) : 96;
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        position: 'top',
        formatter: (params: { dataIndex?: number }) => {
          const cell = cells[params.dataIndex ?? -1];
          if (!cell) return '';
          const titleLine = `${yLabels[cell.y] ?? ''} × ${xLabels[cell.x] ?? ''}`;
          return buildTooltipHtml(theme, titleLine, [
            { color: colorOf(cell.status), label: ariaLabel, value: cell.detail ?? cell.label ?? cell.status },
          ]);
        },
      }),
      grid: {
        top: 10,
        left: 8,
        right: 12,
        bottom: 12,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'category',
        data: xLabels,
        axisLine: { lineStyle: { color: theme.gridLine ?? theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 10, rotate: xLabels.length > 6 ? 25 : 0, width: 72, overflow: 'truncate' },
      },
      yAxis: {
        type: 'category',
        data: yLabels,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: yLabelWidth, overflow: 'truncate' },
      },
      series: [
        {
          name: ariaLabel,
          type: 'heatmap',
          data: cells.map(cell => ({
            value: [cell.x, cell.y, 1],
            itemStyle: { color: colorOf(cell.status), borderColor: theme.panel, borderWidth: 2, borderRadius: 2 },
          })),
        },
      ],
    };
  }, [ariaLabel, cells, containerWidth, theme, xLabels, yLabels]);

  const cellMap = useMemo(() => {
    const map = new Map<string, HeatmapCell>();
    for (const c of cells) map.set(`${c.x}:${c.y}`, c);
    return map;
  }, [cells]);

  const renderTable = xLabels.length > 0 && yLabels.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            {xLabels.map((xl, xi) => <Th key={`${xl}-${xi}`}>{xl}</Th>)}
          </tr>
        </THead>
        <TBody>
          {yLabels.map((yl, yi) => (
            <Tr key={`${yl}-${yi}`}>
              <Td className="max-w-[140px] truncate font-medium">{yl}</Td>
              {xLabels.map((_xl, xi) => {
                const cell = cellMap.get(`${xi}:${yi}`);
                return <Td key={xi} className="text-muted">{cell ? (cell.label ?? cell.status) : '—'}</Td>;
              })}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (!cells.length || !xLabels.length || !yLabels.length) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height: 120 }}>
        {t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (onCellClick && pick.enabled ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={computedHeight}
          syncGroup={syncGroup}
          skeletonVariant="heatmap"
          className={onCellClick || pick.enabled ? 'cursor-pointer' : undefined}
          ariaLabel={ariaLabel}
          onMark={(_s, dataIndex, _dt, shift) => {
            const cell = cells[dataIndex];
            if (!cell) return;
            if (!shift && onCellClick) {
              onCellClick(cell.x, cell.y);
              return;
            }
            if (pick.enabled) {
              pick.select(
                {
                  key: `${cell.x}:${cell.y}`,
                  label: `${yLabels[cell.y] ?? ''} · ${xLabels[cell.x] ?? ''}`,
                  detail: cell.detail ?? cell.label ?? cell.status,
                },
                shift,
              );
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface MatrixHeatmapCell {
  x: number;
  y: number;
  /** Numeric value in continuous mode; null explicitly denotes missing data distinct from real 0. */
  value?: number | null;
  status?: 'ok' | 'warn' | 'bad' | 'info' | 'neutral';
  label?: string;
  detail?: string;
}

export interface MatrixHeatmapChartProps {
  sourceKey: string;
  xLabels: string[];
  yLabels: string[];
  cells: MatrixHeatmapCell[];
  mode?: 'discrete' | 'continuous';
  min?: number;
  max?: number;
  valueUnit?: string;
  formatValue?: (value: number) => string;
  colorRange?: string[];
  showValues?: boolean;
  showVisualMap?: boolean;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onCellClick?: (x: number, y: number, cell?: MatrixHeatmapCell) => void;
}

function parseSimpleRgb(color: string): [number, number, number] | null {
  const trimmed = color.trim();
  const hex3 = /^#([\da-f])([\da-f])([\da-f])$/i.exec(trimmed);
  if (hex3) return [parseInt(hex3[1] + hex3[1], 16), parseInt(hex3[2] + hex3[2], 16), parseInt(hex3[3] + hex3[3], 16)];
  const hex6 = /^#([\da-f]{2})([\da-f]{2})([\da-f]{2})$/i.exec(trimmed);
  if (hex6) return [parseInt(hex6[1], 16), parseInt(hex6[2], 16), parseInt(hex6[3], 16)];
  const rgb = /^rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)/i.exec(trimmed);
  if (rgb) return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3])];
  return null;
}

function interpolateRampColor(colors: string[], ratio: number): string {
  if (!colors.length) return '';
  if (colors.length === 1) return colors[0];
  const clamped = Math.max(0, Math.min(1, Number.isFinite(ratio) ? ratio : 0));
  const pos = clamped * (colors.length - 1);
  const lo = Math.floor(pos);
  const hi = Math.min(colors.length - 1, lo + 1);
  const t = pos - lo;
  const c0 = parseSimpleRgb(colors[lo]);
  const c1 = parseSimpleRgb(colors[hi]);
  if (!c0 || !c1) return colors[t < 0.5 ? lo : hi];
  const r = Math.round(c0[0] + (c1[0] - c0[0]) * t);
  const g = Math.round(c0[1] + (c1[1] - c0[1]) * t);
  const b = Math.round(c0[2] + (c1[2] - c0[2]) * t);
  return `rgb(${r}, ${g}, ${b})`;
}

/** Interactive discrete or continuous numeric matrix heatmap (e.g. 7x24 activity) with honest null gaps. */
export function MatrixHeatmapChart({
  sourceKey,
  xLabels,
  yLabels,
  cells,
  mode = 'continuous',
  min,
  max,
  valueUnit = '',
  formatValue = formatStatValue,
  colorRange,
  showValues = false,
  showVisualMap = true,
  height,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onCellClick,
}: MatrixHeatmapChartProps) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`matrix:${sourceKey}`);
  const formatValueRef = useRef(formatValue);
  formatValueRef.current = formatValue;
  const computedHeight = height ?? Math.max(180, Math.min(380, yLabels.length * 26 + (mode === 'continuous' && showVisualMap ? 88 : 56)));

  const cellMap = useMemo(() => {
    const map = new Map<string, MatrixHeatmapCell>();
    for (const c of cells) map.set(`${c.x}:${c.y}`, c);
    return map;
  }, [cells]);

  const numericExtent = useMemo(() => {
    let lo = Infinity;
    let hi = -Infinity;
    let count = 0;
    for (const c of cells) {
      if (typeof c.value === 'number' && Number.isFinite(c.value)) {
        lo = Math.min(lo, c.value);
        hi = Math.max(hi, c.value);
        count += 1;
      }
    }
    if (count === 0) return { min: min ?? 0, max: max ?? 1, hasNumeric: false };
    const resolvedMin = min ?? lo;
    const resolvedMax = max ?? (hi === resolvedMin ? resolvedMin + 1 : hi);
    return { min: resolvedMin, max: Math.max(resolvedMin + 1e-6, resolvedMax), hasNumeric: true };
  }, [cells, max, min]);

  const option = useMemo<EChartsCoreOption>(() => {
    const isNarrow = containerWidth > 0 && containerWidth < 460;
    const yLabelWidth = isNarrow ? Math.max(52, Math.min(82, Math.floor(containerWidth * 0.24))) : 96;
    const isContinuous = mode === 'continuous';
    const seq = colorRange?.length ? colorRange : (theme.sequential?.length ? theme.sequential : [theme.panel2, theme.accent]);
    const showLegendBar = isContinuous && showVisualMap && numericExtent.hasNumeric;

    const seriesData = cells.map(cell => {
      if (isContinuous) {
        const isMissing = cell.value === null || cell.value === undefined || !Number.isFinite(cell.value);
        if (isMissing) {
          // '-' keeps the missing cell out of visualMap interpolation so null stays distinct from real 0.
          return {
            value: [cell.x, cell.y, '-'],
            itemStyle: {
              color: 'transparent',
              borderColor: theme.line,
              borderWidth: 1,
              borderType: 'dashed',
              borderRadius: 2,
            },
          };
        }
        const ratio = (cell.value! - numericExtent.min) / (numericExtent.max - numericExtent.min);
        const bg = interpolateRampColor(seq, ratio);
        return {
          value: [cell.x, cell.y, cell.value],
          itemStyle: { borderColor: theme.panel, borderWidth: 1.5, borderRadius: 2 },
          ...(showValues ? { label: { color: contrastInk(bg, theme) } } : {}),
        };
      }
      const bg = resolveToneColor(theme, cell.status ?? 'neutral');
      return {
        value: [cell.x, cell.y, 1],
        itemStyle: { color: bg, borderColor: theme.panel, borderWidth: 1.5, borderRadius: 2 },
        ...(showValues ? { label: { color: contrastInk(bg, theme) } } : {}),
      };
    });

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        position: 'top',
        formatter: (params: { dataIndex?: number }) => {
          const cell = cells[params.dataIndex ?? -1];
          if (!cell) return '';
          const titleLine = `${yLabels[cell.y] ?? ''} × ${xLabels[cell.x] ?? ''}`;
          if (isContinuous) {
            const isMissing = cell.value === null || cell.value === undefined || !Number.isFinite(cell.value);
            return buildTooltipHtml(theme, titleLine, [
              {
                label: ariaLabel,
                value: isMissing ? t('chart.missing') : `${formatValueRef.current(cell.value!)}${valueUnit ? ` ${valueUnit}` : ''}`,
                muted: isMissing,
              },
              ...(cell.detail ? [{ label: '', value: cell.detail, muted: true }] : []),
            ]);
          }
          return buildTooltipHtml(theme, titleLine, [
            { color: resolveToneColor(theme, cell.status ?? 'neutral'), label: ariaLabel, value: cell.detail ?? cell.label ?? cell.status ?? '—' },
          ]);
        },
      }),
      grid: {
        top: 10,
        left: 8,
        right: 12,
        bottom: showLegendBar ? 42 : 12,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'category',
        data: xLabels,
        axisLine: { lineStyle: { color: theme.gridLine ?? theme.line } },
        axisTick: { show: false },
        axisLabel: {
          color: theme.dim,
          fontSize: 10,
          interval: xLabels.length > 16 ? (isNarrow ? 3 : 1) : 0,
          hideOverlap: true,
        },
      },
      yAxis: {
        type: 'category',
        data: yLabels,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: yLabelWidth, overflow: 'truncate' },
      },
      ...(showLegendBar
        ? {
            visualMap: {
              type: 'continuous',
              min: numericExtent.min,
              max: numericExtent.max,
              orient: 'horizontal',
              left: 'center',
              bottom: 0,
              itemWidth: 10,
              itemHeight: isNarrow ? 96 : 140,
              text: [
                `${formatValueRef.current(numericExtent.max)}${valueUnit ? ` ${valueUnit}` : ''}`,
                `${formatValueRef.current(numericExtent.min)}${valueUnit ? ` ${valueUnit}` : ''}`,
              ],
              textStyle: { color: theme.dim, fontSize: 10, fontFamily: theme.fontMono },
              inRange: { color: seq },
            },
          }
        : {}),
      series: [
        {
          name: ariaLabel,
          type: 'heatmap',
          data: seriesData,
          label: showValues
            ? {
                show: true,
                fontSize: 10,
                fontFamily: theme.fontMono,
                color: theme.text,
                formatter: (params: { dataIndex?: number }) => {
                  const cell = cells[params.dataIndex ?? -1];
                  if (!cell) return '';
                  if (isContinuous) {
                    return typeof cell.value === 'number' && Number.isFinite(cell.value) ? formatValueRef.current(cell.value) : '';
                  }
                  return cell.label ?? '';
                },
              }
            : { show: false },
        },
      ],
    };
  }, [ariaLabel, cells, colorRange, containerWidth, mode, numericExtent, showValues, showVisualMap, t, theme, valueUnit, xLabels, yLabels]);

  const renderTable = xLabels.length > 0 && yLabels.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            {xLabels.map((xl, xi) => <Th key={`${xl}-${xi}`} align="right">{xl}</Th>)}
          </tr>
        </THead>
        <TBody>
          {yLabels.map((yl, yi) => (
            <Tr key={`${yl}-${yi}`}>
              <Td className="max-w-[140px] truncate font-medium">{yl}</Td>
              {xLabels.map((_xl, xi) => {
                const cell = cellMap.get(`${xi}:${yi}`);
                if (!cell) return <Td key={xi} align="right" className="text-dim">—</Td>;
                if (mode === 'continuous') {
                  const isMissing = cell.value === null || cell.value === undefined || !Number.isFinite(cell.value);
                  return (
                    <Td key={xi} align="right" className={`tabular-nums ${isMissing ? 'text-dim' : 'text-fg'}`}>
                      {isMissing ? '—' : `${formatValueRef.current(cell.value!)}${valueUnit ? ` ${valueUnit}` : ''}`}
                    </Td>
                  );
                }
                return <Td key={xi} align="right" className="text-muted">{cell.label ?? cell.status ?? '—'}</Td>;
              })}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (!cells.length || !xLabels.length || !yLabels.length) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height: 140 }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? ((onCellClick || pick.enabled) ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={computedHeight}
          syncGroup={syncGroup}
          skeletonVariant="heatmap"
          className={onCellClick || pick.enabled ? 'cursor-pointer' : undefined}
          ariaLabel={ariaLabel}
          onMark={(_s, dataIndex, _dt, shift) => {
            const cell = cells[dataIndex];
            if (!cell) return;
            if (!shift && onCellClick) {
              onCellClick(cell.x, cell.y, cell);
              return;
            }
            if (pick.enabled) {
              const detail = mode === 'continuous'
                ? (typeof cell.value === 'number' && Number.isFinite(cell.value)
                    ? `${formatValue(cell.value)}${valueUnit ? ` ${valueUnit}` : ''}`
                    : t('chart.missing'))
                : (cell.detail ?? cell.label ?? cell.status ?? '—');
              pick.select(
                { key: `${cell.x}:${cell.y}`, label: `${yLabels[cell.y] ?? ''} · ${xLabels[cell.x] ?? ''}`, detail },
                shift,
              );
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface WaterfallRow {
  key: string;
  label: string;
  startMs: number;
  endMs: number;
  tone?: Tone;
  detail?: string;
}

/** Interactive Gantt / step execution waterfall chart with localized headers, click focus, and table toggle. */
export function TimelineWaterfallChart({
  sourceKey,
  rows,
  originMs,
  height,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  onRowClick,
}: {
  sourceKey: string;
  rows: WaterfallRow[];
  originMs: number;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  onRowClick?: (key: string) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`waterfall:${sourceKey}`);
  const safeOrigin = Number.isFinite(originMs) ? originMs : 0;
  const validRows = useMemo(
    () => rows.filter(r => Number.isFinite(r.startMs) && Number.isFinite(r.endMs)),
    [rows],
  );
  const computedHeight = height ?? Math.max(150, Math.min(360, validRows.length * 26 + 44));

  const option = useMemo<EChartsCoreOption>(() => {
    const reversed = [...validRows].reverse();
    const offsets = reversed.map(r => Math.max(0, r.startMs - safeOrigin));
    const durations = reversed.map(r => ({
      value: Math.max(1, r.endMs - r.startMs),
      itemStyle: { color: resolveToneColor(theme, r.tone ?? 'accent'), borderRadius: 2 },
    }));
    const maxEnd = Math.max(1000, ...reversed.map(r => Math.max(0, r.endMs - safeOrigin)));
    const isNarrow = containerWidth > 0 && containerWidth < 460;
    const labelWidth = isNarrow ? Math.max(66, Math.min(96, Math.floor(containerWidth * 0.28))) : 108;

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'axis',
        axisPointer: { type: 'shadow', shadowStyle: { color: theme.panel2, opacity: 0.35 } },
        formatter: (params: unknown) => {
          const first = Array.isArray(params) ? params[0] : params;
          const revIdx = (first as { dataIndex?: number })?.dataIndex ?? -1;
          const row = reversed[revIdx];
          if (!row) return '';
          const dur = Math.max(0, row.endMs - row.startMs);
          const off = Math.max(0, row.startMs - safeOrigin);
          const rowsHtml: { color?: string; label: string; value: string; muted?: boolean }[] = [
            { label: t('chart.offset'), value: `+${formatOffsetMs(off)}`, color: resolveToneColor(theme, row.tone ?? 'accent') },
            { label: t('chart.duration'), value: formatOffsetMs(dur) },
          ];
          if (row.detail) rowsHtml.push({ label: '', value: row.detail, muted: true });
          return buildTooltipHtml(theme, row.label, rowsHtml);
        },
      }),
      grid: {
        top: 8,
        left: 8,
        right: 14,
        bottom: 10,
        outerBoundsMode: 'same',
        outerBoundsContain: 'axisLabel',
      },
      xAxis: {
        type: 'value',
        max: maxEnd,
        axisLine: { lineStyle: { color: theme.gridLine ?? theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 10, formatter: (val: number) => `+${formatOffsetMs(val)}` },
        splitLine: { lineStyle: { color: theme.gridLine ?? theme.line, type: 'dashed' } },
      },
      yAxis: {
        type: 'category',
        data: reversed.map(r => r.label),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: labelWidth, overflow: 'truncate' },
      },
      series: [
        {
          name: 'offset',
          type: 'bar',
          stack: 'wf',
          silent: true,
          barMaxWidth: 14,
          itemStyle: { color: 'transparent' },
          data: offsets,
        },
        {
          name: ariaLabel,
          type: 'bar',
          stack: 'wf',
          barMaxWidth: 14,
          data: durations,
        },
      ],
    };
  }, [ariaLabel, containerWidth, safeOrigin, t, theme, validRows]);

  const renderTable = validRows.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            <Th align="right">{t('chart.offset')}</Th>
            <Th align="right">{t('chart.duration')}</Th>
          </tr>
        </THead>
        <TBody>
          {validRows.map(row => (
            <Tr key={row.key} onClick={onRowClick ? () => onRowClick(row.key) : undefined}>
              <Td className="max-w-[200px] truncate">{row.label}</Td>
              <Td align="right" className="tabular-nums text-muted">+{formatOffsetMs(Math.max(0, row.startMs - safeOrigin))}</Td>
              <Td align="right" className="tabular-nums">{formatOffsetMs(Math.max(0, row.endMs - row.startMs))}</Td>
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (validRows.length === 0) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height: 120 }}>
        {t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (onRowClick && pick.enabled ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={computedHeight}
          syncGroup={syncGroup}
          skeletonVariant="bar"
          className={onRowClick || pick.enabled ? 'cursor-pointer' : undefined}
          ariaLabel={ariaLabel}
          onMark={(_s, revIdx, _dt, shift) => {
            const row = validRows[validRows.length - 1 - revIdx];
            if (!row) return;
            if (!shift && onRowClick) {
              onRowClick(row.key);
              return;
            }
            if (pick.enabled) {
              const dur = Math.max(0, row.endMs - row.startMs);
              pick.select({ key: row.key, label: row.label, detail: row.detail ?? formatOffsetMs(dur) }, shift);
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface SankeyNode {
  key?: string;
  name: string;
  tone?: Tone;
  color?: string;
  value?: number;
}

export interface SankeyLink {
  source: string;
  target: string;
  value: number;
  tone?: Tone;
  detail?: string;
  placeholder?: boolean;
}

/** Interactive Sankey flow chart with stable node keys, node flow value labels, and weak dashed zero-flow links. */
export function SankeyFlowChart({
  sourceKey,
  nodes,
  links,
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  formatValue = formatStatValue,
  onNodeClick,
}: {
  sourceKey: string;
  nodes: SankeyNode[];
  links: SankeyLink[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  formatValue?: (value: number) => string;
  onNodeClick?: (key: string, node?: SankeyNode) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`sankey:${sourceKey}`);
  const formatValueRef = useRef(formatValue);
  formatValueRef.current = formatValue;

  const nodeMeta = useMemo(() => {
    const byId = new Map<string, SankeyNode & { id: string }>();
    const byName = new Map<string, SankeyNode & { id: string }>();
    const normalized: (SankeyNode & { id: string })[] = [];
    for (const n of nodes) {
      const id = n.key ?? n.name;
      if (byId.has(id)) continue;
      const entry = { ...n, id };
      byId.set(id, entry);
      if (!byName.has(n.name)) byName.set(n.name, entry);
      normalized.push(entry);
    }
    const resolveId = (ref: string) => byId.get(ref)?.id ?? byName.get(ref)?.id ?? ref;
    const edgeMap = new Map<string, SankeyLink>();
    for (const l of links) {
      if (!Number.isFinite(l.value)) continue;
      const isPlaceholder = Boolean(l.placeholder);
      if (!isPlaceholder && l.value <= 0) continue;
      if (isPlaceholder && l.value < 0) continue;
      const src = resolveId(l.source);
      const tgt = resolveId(l.target);
      if (!byId.has(src) || !byId.has(tgt) || src === tgt) continue;
      const edgeKey = `${src}\0${tgt}`;
      const existing = edgeMap.get(edgeKey);
      if (!existing) {
        edgeMap.set(edgeKey, { ...l, source: src, target: tgt, placeholder: isPlaceholder && l.value <= 0 });
      } else {
        const nextVal = existing.value + l.value;
        if (!Number.isFinite(nextVal)) continue;
        const stillPlaceholder = Boolean(existing.placeholder && isPlaceholder && nextVal <= 0);
        edgeMap.set(edgeKey, {
          ...existing,
          value: nextVal,
          placeholder: stillPlaceholder,
          tone: existing.tone ?? l.tone,
          detail: existing.detail && l.detail && existing.detail !== l.detail ? undefined : (existing.detail ?? l.detail),
        });
      }
    }
    const validLinks = [...edgeMap.values()].filter(l =>
      Number.isFinite(l.value) && (l.value > 0 || (Boolean(l.placeholder) && l.value === 0)),
    );
    const totals = new Map<string, { incoming: number; outgoing: number }>();
    for (const l of validLinks) {
      if (!(l.value > 0) || l.placeholder) continue;
      const srcSum = totals.get(l.source) ?? { incoming: 0, outgoing: 0 };
      srcSum.outgoing += l.value;
      totals.set(l.source, srcSum);
      const tgtSum = totals.get(l.target) ?? { incoming: 0, outgoing: 0 };
      tgtSum.incoming += l.value;
      totals.set(l.target, tgtSum);
    }
    const flowOf = (id: string, explicit?: number) => {
      if (typeof explicit === 'number' && Number.isFinite(explicit)) return explicit;
      const sums = totals.get(id);
      return sums ? Math.max(sums.incoming, sums.outgoing) : 0;
    };
    return { normalized, byId, links: validLinks, resolveId, flowOf };
  }, [links, nodes]);

  const option = useMemo<EChartsCoreOption>(() => {
    const isNarrow = containerWidth > 0 && containerWidth < 460;
    const maxLink = Math.max(1, ...nodeMeta.links.map(l => (l.value > 0 ? l.value : 0)));

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.text },
      tooltip: baseTooltipOption(theme, {
        trigger: 'item',
        formatter: (params: { dataType?: string; dataIndex?: number; name?: string }) => {
          if (params.dataType === 'edge') {
            const l = nodeMeta.links[params.dataIndex ?? -1];
            if (!l) return '';
            const srcNode = nodeMeta.byId.get(l.source);
            const tgtNode = nodeMeta.byId.get(l.target);
            const heading = `${srcNode?.name ?? l.source} → ${tgtNode?.name ?? l.target}`;
            return buildTooltipHtml(theme, heading, [
              {
                label: t('chart.flow'),
                value: l.detail ?? formatValueRef.current(l.value),
                muted: l.placeholder || l.value <= 0,
              },
            ]);
          }
          const node = nodeMeta.byId.get(params.name ?? '');
          const total = node ? nodeMeta.flowOf(node.id, node.value) : 0;
          return buildTooltipHtml(theme, node?.name ?? params.name ?? '', [
            { label: t('chart.flow'), value: formatValueRef.current(total) },
          ]);
        },
      }),
      series: [
        {
          type: 'sankey',
          left: 10,
          right: isNarrow ? 76 : 104,
          top: 10,
          bottom: 10,
          nodeGap: 14,
          layoutIterations: 32,
          labelLayout: { moveOverlap: 'shiftY' },
          emphasis: { focus: 'adjacency' },
          lineStyle: { color: 'source', curveness: 0.45, opacity: 0.34 },
          label: {
            color: theme.text,
            fontSize: 11,
            formatter: (params: { name?: string }) => {
              const node = nodeMeta.byId.get(params.name ?? '');
              if (!node) return params.name ?? '';
              const total = nodeMeta.flowOf(node.id, node.value);
              return total > 0 ? `${node.name}  ${formatValueRef.current(total)}` : node.name;
            },
          },
          data: nodeMeta.normalized.map((n, idx) => ({
            name: n.id,
            itemStyle: { color: resolveCategoryColor(theme, n.tone, n.color, idx), borderWidth: 0 },
          })),
          links: nodeMeta.links.map(l => {
            const isPlaceholder = Boolean(l.placeholder || l.value <= 0);
            return {
              source: l.source,
              target: l.target,
              value: isPlaceholder ? Math.max(0.001, maxLink * 0.005) : l.value,
              lineStyle: isPlaceholder
                ? { color: theme.dim, opacity: 0.28, type: 'dashed', width: 1 }
                : l.tone
                  ? { color: resolveToneColor(theme, l.tone), opacity: 0.45 }
                  : undefined,
            };
          }),
        },
      ],
    };
  }, [containerWidth, nodeMeta, t, theme]);

  const renderTable = nodeMeta.links.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{t('chart.source')}</Th>
            <Th>{t('chart.target')}</Th>
            <Th align="right">{t('chart.flow')}</Th>
          </tr>
        </THead>
        <TBody>
          {nodeMeta.links.map((l, i) => {
            const srcNode = nodeMeta.byId.get(l.source);
            const tgtNode = nodeMeta.byId.get(l.target);
            return (
              <Tr
                key={`${l.source}-${l.target}-${i}`}
                onClick={onNodeClick ? () => onNodeClick(tgtNode?.id ?? l.target, tgtNode) : undefined}
              >
                <Td>{srcNode?.name ?? l.source}</Td>
                <Td>{tgtNode?.name ?? l.target}</Td>
                <Td align="right" className="tabular-nums">{l.detail ?? formatValueRef.current(l.value)}</Td>
              </Tr>
            );
          })}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (!nodeMeta.normalized.length || !nodeMeta.links.length) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height: 140 }}>
        {t('chart.noData')}
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? (onNodeClick && pick.enabled ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={height}
          syncGroup={syncGroup}
          skeletonVariant="line"
          className={onNodeClick || pick.enabled ? 'cursor-pointer' : undefined}
          ariaLabel={ariaLabel}
          onMark={(_s, dataIndex, dataType, shift) => {
            if (dataType === 'node') {
              const node = nodeMeta.normalized[dataIndex];
              if (!node) return;
              if (!shift && onNodeClick) {
                onNodeClick(node.id, node);
                return;
              }
              if (pick.enabled) {
                pick.select({ key: `node:${node.id}`, label: node.name, detail: ariaLabel }, shift);
              }
            } else if (dataType === 'edge') {
              const l = nodeMeta.links[dataIndex];
              if (l && pick.enabled) {
                const srcNode = nodeMeta.byId.get(l.source);
                const tgtNode = nodeMeta.byId.get(l.target);
                pick.select(
                  {
                    key: `edge:${l.source}->${l.target}`,
                    label: `${srcNode?.name ?? l.source} → ${tgtNode?.name ?? l.target}`,
                    detail: l.detail ?? formatValueRef.current(l.value),
                  },
                  shift,
                );
              }
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
  );
}
