import { useMemo, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import {
  areaLinearGradient,
  axisCrossPointer,
  baseTooltipOption,
  buildTooltipHtml,
  formatStatValue,
  resolveToneColor,
  useChartHost,
} from './chartUtils';
import type { EChartsCoreOption } from './echartsCore';
import { useChartPick } from './useChartPick';
import { InteractiveChartFrame, selectionValue } from './InteractiveChartFrame';

export type TrendAggregate = 'sum' | 'avg' | 'last' | 'none' | 'values';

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
  /** Unit of the unformatted samples, before axis scaling. */
  unit?: string;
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
  pointNotes,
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
  /** Per-category context for tooltips and the table, separate from the selection key. */
  pointNotes?: (string | undefined)[];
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
        if (!summary) return;
        const action =
          onRangeSelect && rangeActionLabel
            ? { label: rangeActionLabel, run: () => onRangeSelect(dates[lo], dates[hi]) }
            : undefined;
        pick.select(
          {
            key: JSON.stringify(pointKeys),
            pointKeys,
            axis: 'category',
            samples: series.flatMap(s => s.aggregate === 'none' ? [] : pointKeys.map((key, i) => ({
              key, series: s.name, value: s.data[lo + i] ?? null, unit: s.unit,
            }))),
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
          const note = pointNotes?.[idx];
          if (note) rows.push({ label: '', value: note });
          return buildTooltipHtml(theme, heading, rows);
        },
      }),
      ...(legend
        ? {
            legend: {
              // The plot reserves a single legend row, including on narrow cards.
              type: 'scroll',
              pageIconSize: 11,
              pageIconColor: theme.muted,
              pageIconInactiveColor: theme.line,
              pageTextStyle: { color: theme.muted, fontSize: 11 },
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
  }, [areaGradient, boundaryGap, dates, hasBars, hasSecondAxis, legend, markAreas, markLines, pointNotes, ribbons, selectionLabels, series, stackMode, stackedPercentTotals, stableLeftAxis, stableRightAxis, t, theme]);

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
              <Td className="whitespace-nowrap font-mono text-muted">
                {selectionLabels[rowIdx] ?? date}
                {pointNotes?.[rowIdx] && <div className="font-sans text-warn">{pointNotes[rowIdx]}</div>}
              </Td>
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
