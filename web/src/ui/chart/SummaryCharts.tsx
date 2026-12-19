import { BarChart3, ChevronDown, ChevronUp, Table2 } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { IconButton } from '../IconButton';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { Tooltip } from '../Tooltip';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import type { EChartsCoreOption } from './echartsCore';
import { readChartTheme, seriesColor, type ChartTheme } from './theme';
import { useChartPick } from './useChartPick';

function resolveToneColor(theme: ChartTheme, tone: Tone | undefined, fallbackIndex = 0): string {
  switch (tone) {
    case 'ok':
      return theme.ok;
    case 'warn':
      return theme.warn;
    case 'bad':
      return theme.danger;
    case 'info':
      return seriesColor(theme, 1);
    case 'neutral':
      return theme.dim;
    case 'accent':
      return theme.accent;
    default:
      return fallbackIndex === 0 ? theme.accent : seriesColor(theme, fallbackIndex);
  }
}

function escapeHtml(text: string): string {
  return text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function formatStatValue(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  return Number.isInteger(value) ? value.toLocaleString() : value.toFixed(2).replace(/\.?0+$/, '');
}

/** Shared wrapper adding Chart <-> Data Table switching and optional collapse to any chart. */
export function InteractiveChartFrame({
  title,
  hint,
  extra,
  showTableToggle = true,
  collapsible = false,
  defaultCollapsed = false,
  table,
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
  children: ReactNode;
  className?: string;
}) {
  const { t } = useTranslation('ui');
  const [view, setView] = useState<'chart' | 'table'>('chart');
  const [collapsed, setCollapsed] = useState(defaultCollapsed);
  const hasToolbar = Boolean(title || extra || (showTableToggle && table) || collapsible);

  return (
    <div className={`min-w-0 ${className}`}>
      {hasToolbar && (
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            {title && <span className="truncate text-xs font-medium text-muted">{title}</span>}
            {!collapsed && hint && <span className="hidden truncate text-[11px] text-dim sm:inline">{hint}</span>}
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {!collapsed && extra}
            {showTableToggle && table && !collapsed && (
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
      {!collapsed && (view === 'table' && table ? table : children)}
    </div>
  );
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

/** Interactive multi-series line/bar combo chart with drag-to-brush Ask Picus, click drilldown, and table toggle. */
export function TrendComboChart({
  sourceKey,
  dates,
  series,
  yAxis,
  markAreas,
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  legend = true,
  boundaryGap,
  showTableToggle = true,
  enableBrush = true,
  rangeActionLabel,
  onRangeSelect,
  onPointClick,
  emptyText,
}: {
  sourceKey: string;
  dates: string[];
  series: TrendSeries[];
  yAxis?: [TrendAxisOption] | [TrendAxisOption, TrendAxisOption];
  markAreas?: TrendMarkArea[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  legend?: boolean;
  boundaryGap?: boolean;
  showTableToggle?: boolean;
  enableBrush?: boolean;
  rangeActionLabel?: string;
  onRangeSelect?: (fromDate: string, toDate: string) => void;
  onPointClick?: (date: string, index: number, seriesIndex: number) => void;
  emptyText?: string;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`trend:${sourceKey}`);
  const hasSecondAxis = useMemo(() => series.some(s => s.yAxisIndex === 1) || (yAxis?.length ?? 0) > 1, [series, yAxis]);
  const hasBars = useMemo(() => series.some(s => s.type === 'bar'), [series]);
  const categories = useMemo(() => dates.map((_, i) => i), [dates]);

  const timeSelection = useMemo(() => {
    if (!enableBrush || !pick.enabled || dates.length === 0) return undefined;
    const ranges = pick.items
      .map(item => item.range)
      .filter((r): r is readonly [number, number] => Boolean(r))
      .map(([a, b]): [number, number] => [a, b]);
    return {
      categories,
      ranges,
      onClear: pick.clear,
      onSelect(fromIdx: number, toIdx: number, append: boolean) {
        const a = Math.max(0, Math.min(dates.length - 1, Math.round(fromIdx)));
        const b = Math.max(0, Math.min(dates.length - 1, Math.round(toIdx)));
        const lo = Math.min(a, b);
        const hi = Math.max(a, b);
        const fromLabel = dates[lo];
        const toLabel = dates[hi];
        const summary = series
          .map(s => {
            let sum = 0;
            let count = 0;
            for (let i = lo; i <= hi; i++) {
              const v = s.data[i];
              if (typeof v === 'number' && Number.isFinite(v)) {
                sum += v;
                count += 1;
              }
            }
            return `${s.name}: ${count > 0 ? formatStatValue(sum) : '—'}`;
          })
          .join(' · ');
        const action =
          onRangeSelect && rangeActionLabel
            ? { label: rangeActionLabel, run: () => onRangeSelect(fromLabel, toLabel) }
            : undefined;
        pick.select(
          {
            key: `${lo}:${hi}`,
            label: lo === hi ? `${ariaLabel} · ${fromLabel}` : `${ariaLabel} · ${fromLabel}–${toLabel}`,
            detail: summary,
            range: [lo, hi],
          },
          append,
          action,
        );
      },
    };
  }, [ariaLabel, categories, dates, enableBrush, onRangeSelect, pick, rangeActionLabel, series]);

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const axisOpt = (idx: 0 | 1): TrendAxisOption => (yAxis && yAxis[idx]) || {};
    const useBoundaryGap = boundaryGap ?? hasBars;

    const ecSeries = series.map((s, idx) => {
      const color = s.color ?? resolveToneColor(theme, s.tone, idx);
      const base: Record<string, unknown> = {
        name: s.name,
        type: s.type,
        yAxisIndex: s.yAxisIndex ?? 0,
        data: s.data,
        itemStyle: s.type === 'bar' ? { color, borderRadius: s.stack ? 0 : [3, 3, 0, 0] } : { color },
      };
      if (s.stack) base.stack = s.stack;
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
        if (s.area) base.areaStyle = { color, opacity: 0.13 };
      } else {
        base.barMaxWidth = s.barMaxWidth ?? 18;
      }
      if (s.markLineValue !== undefined) {
        base.markLine = {
          silent: true,
          symbol: 'none',
          lineStyle: { color: theme.warn, type: 'dashed', width: 1.2 },
          label: { show: Boolean(s.markLineLabel), formatter: s.markLineLabel ?? '', color: theme.warn, fontSize: 10, position: 'insideEndTop' },
          data: [{ yAxis: s.markLineValue }],
        };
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
      return base;
    });

    const leftAxis = axisOpt(0);
    const rightAxis = axisOpt(1);
    const yAxes: Record<string, unknown>[] = [
      {
        type: 'value',
        name: leftAxis.name,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'left', padding: [0, 0, 2, -6] },
        minInterval: leftAxis.minInterval ?? 1,
        max: leftAxis.max,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, formatter: leftAxis.formatLabel },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
    ];
    if (hasSecondAxis) {
      yAxes.push({
        type: 'value',
        name: rightAxis.name,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'right', padding: [0, -6, 2, 0] },
        minInterval: rightAxis.minInterval ?? 1,
        max: rightAxis.max,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, formatter: rightAxis.formatLabel },
        splitLine: { show: false },
      });
    }

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'axis',
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        axisPointer: {
          type: hasBars ? 'shadow' : 'line',
          lineStyle: { color: theme.lineStrong, type: 'dashed' },
          shadowStyle: { color: theme.panel2, opacity: 0.35 },
        },
      },
      ...(legend
        ? {
            legend: {
              bottom: 0,
              itemWidth: 12,
              itemHeight: 8,
              itemGap: 14,
              textStyle: { color: theme.muted, fontSize: 11 },
            },
          }
        : {}),
      grid: {
        top: leftAxis.name || rightAxis.name ? 28 : 14,
        left: 42,
        right: hasSecondAxis ? 44 : 14,
        bottom: legend ? 46 : 24,
        containLabel: false,
      },
      xAxis: {
        type: 'category',
        data: dates,
        boundaryGap: useBoundaryGap,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11, hideOverlap: true },
      },
      yAxis: yAxes,
      series: ecSeries,
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [boundaryGap, dates, hasBars, hasSecondAxis, legend, markAreas, paletteKey, series, yAxis]);

  const table = dates.length > 0 ? (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>#</Th>
            {series.map(s => (
              <Th key={s.name} align="right">{s.name}</Th>
            ))}
          </tr>
        </THead>
        <TBody>
          {dates.map((date, rowIdx) => (
            <Tr key={`${date}-${rowIdx}`}>
              <Td className="whitespace-nowrap font-mono text-muted">{date}</Td>
              {series.map(s => (
                <Td key={s.name} align="right" className="tabular-nums">{formatStatValue(s.data[rowIdx])}</Td>
              ))}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (dates.length === 0) {
    return (
      <div className="flex items-center justify-center text-xs text-dim" style={{ height }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (enableBrush && pick.enabled ? t('chart.brushHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={height}
        ariaLabel={ariaLabel}
        timeSelection={timeSelection}
        onMark={(seriesIndex, dataIndex, _dataType, shift) => {
          const date = dates[dataIndex];
          if (date === undefined) return;
          if (!shift && onPointClick) {
            onPointClick(date, dataIndex, seriesIndex);
            return;
          }
          if (pick.enabled) {
            const detail = series.map(s => `${s.name}: ${formatStatValue(s.data[dataIndex])}`).join(' · ');
            pick.select({ key: `pt:${dataIndex}`, label: `${ariaLabel} · ${date}`, detail, range: [dataIndex, dataIndex] }, shift);
          }
        }}
      />
    </InteractiveChartFrame>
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

/** Interactive horizontal bar / stacked horizontal bar chart with click drilldown, Ask Picus, and table toggle. */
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
  emptyText?: string;
  onItemClick?: (key: string, index: number) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`bar:${sourceKey}`);
  const computedHeight = height ?? Math.max(150, Math.min(340, items.length * 28 + (stackedSeries ? 48 : 24)));

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const reversed = [...items].reverse();
    const isStacked = Boolean(stackedSeries?.length);
    const ecSeries = isStacked
      ? stackedSeries!.map((seg, segIdx) => {
          const color = seg.color ?? resolveToneColor(theme, seg.tone, segIdx);
          return {
            name: seg.name,
            type: 'bar',
            stack: 'total',
            barMaxWidth: 16,
            data: reversed.map(item => item.values?.[segIdx] ?? 0),
            itemStyle: { color },
          };
        })
      : [
          {
            name: unit || ariaLabel,
            type: 'bar',
            barMaxWidth: 16,
            data: reversed.map((item, revIdx) => ({
              value: item.value ?? 0,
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
              formatter: (params: { value?: unknown }) =>
                `${formatStatValue(typeof params.value === 'number' ? params.value : Number(params.value))}${unit ? ` ${unit}` : ''}`,
            },
          },
        ];

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow', shadowStyle: { color: theme.panel2, opacity: 0.35 } },
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
      },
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
      grid: { top: 6, left: 112, right: isStacked ? 16 : 48, bottom: isStacked ? 36 : 8, containLabel: false },
      xAxis: {
        type: 'value',
        minInterval: 1,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { show: isStacked, color: theme.dim, fontSize: 10 },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
      yAxis: {
        type: 'category',
        data: reversed.map(item => item.label),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: 98, overflow: 'truncate' },
      },
      series: ecSeries,
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ariaLabel, items, paletteKey, stackedSeries, unit]);

  const table = items.length > 0 ? (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            {stackedSeries?.length ? (
              stackedSeries.map(seg => <Th key={seg.name} align="right">{seg.name}</Th>)
            ) : (
              <Th align="right">{unit || '#'}</Th>
            )}
          </tr>
        </THead>
        <TBody>
          {items.map(item => (
            <Tr key={item.key} onClick={onItemClick ? () => onItemClick(item.key, items.indexOf(item)) : undefined}>
              <Td className="max-w-[200px] truncate">{item.label}</Td>
              {stackedSeries?.length ? (
                stackedSeries.map((seg, i) => (
                  <Td key={seg.name} align="right" className="tabular-nums">{formatStatValue(item.values?.[i] ?? 0)}</Td>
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
      <div className="flex min-h-[140px] items-center justify-center px-3 text-center text-xs text-dim">
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (onItemClick && pick.enabled ? t('chart.pickHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={computedHeight}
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
            const detail = item.detail ?? (stackedSeries?.length
              ? stackedSeries.map((seg, i) => `${seg.name}: ${item.values?.[i] ?? 0}`).join(' · ')
              : `${formatStatValue(item.value)}${unit ? ` ${unit}` : ''}`);
            pick.select({ key: item.key, label: `${ariaLabel} · ${item.label}`, detail }, shift);
          }
        }}
      />
    </InteractiveChartFrame>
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

/** Interactive 2D bubble/scatter plot with drag-box selection for Ask Picus, thresholds, and table toggle. */
export function BubbleScatterChart({
  sourceKey,
  points,
  xName,
  yName,
  xLog = false,
  yThresholds,
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  emptyText,
  onPointClick,
}: {
  sourceKey: string;
  points: BubblePoint[];
  xName: string;
  yName: string;
  xLog?: boolean;
  yThresholds?: { value: number; label: string; tone?: Tone }[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  emptyText?: string;
  onPointClick?: (key: string) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`scatter:${sourceKey}`);
  const validPoints = useMemo(
    () => points.filter(p => Number.isFinite(p.x) && Number.isFinite(p.y) && (!xLog || p.x > 0)),
    [points, xLog],
  );
  const maxSize = useMemo(() => Math.max(1, ...validPoints.map(p => p.size ?? 1)), [validPoints]);

  const scatterSelection = useMemo(() => {
    if (!pick.enabled || validPoints.length === 0) return undefined;
    const keySet = new Set(pick.items.map(item => item.key));
    const indices = validPoints.flatMap((p, idx) => (keySet.has(p.key) ? [idx] : []));
    return {
      points: validPoints.map(p => ({ x: p.x, y: p.y })),
      indices,
      onSelect(rows: number[], append: boolean) {
        if (!rows.length) return;
        const picked = rows.map(r => validPoints[r]).filter(Boolean);
        if (picked.length === 1) {
          const p = picked[0];
          pick.select({ key: p.key, label: p.label, detail: p.detail ?? `${xName} ${formatStatValue(p.x)} · ${yName} ${formatStatValue(p.y)}` }, append);
        } else {
          const names = picked.slice(0, 6).map(p => p.label).join(', ');
          pick.select(
            {
              key: `box:${picked.map(p => p.key).join(',')}`,
              label: `${ariaLabel} · ${picked.length}`,
              detail: `${names}${picked.length > 6 ? '…' : ''}`,
            },
            append,
          );
        }
      },
    };
  }, [ariaLabel, pick, validPoints, xName, yName]);

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'item',
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        formatter: (params: { dataIndex?: number }) => {
          const p = validPoints[params.dataIndex ?? -1];
          if (!p) return '';
          const body = p.detail ?? `${escapeHtml(xName)}: ${formatStatValue(p.x)} · ${escapeHtml(yName)}: ${formatStatValue(p.y)}`;
          return `<strong>${escapeHtml(p.label)}</strong><br/>${escapeHtml(body)}`;
        },
      },
      grid: { top: 26, left: 48, right: 20, bottom: 34, containLabel: false },
      xAxis: {
        type: xLog ? 'log' : 'value',
        name: xName,
        nameLocation: 'middle',
        nameGap: 22,
        nameTextStyle: { color: theme.dim, fontSize: 11 },
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11 },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
      yAxis: {
        type: 'value',
        name: yName,
        nameTextStyle: { color: theme.dim, fontSize: 11, align: 'left', padding: [0, 0, 2, -6] },
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 11 },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
      series: [
        {
          name: 'points',
          type: 'scatter',
          data: validPoints.map(p => ({
            value: [p.x, p.y],
            symbolSize: p.size !== undefined ? Math.max(8, Math.min(28, 8 + Math.sqrt(Math.max(0, p.size) / maxSize) * 20)) : 10,
            itemStyle: { color: resolveToneColor(theme, p.tone ?? 'accent'), opacity: 0.85 },
          })),
          ...(yThresholds?.length
            ? {
                markLine: {
                  silent: true,
                  symbol: 'none',
                  data: yThresholds.map(th => ({
                    yAxis: th.value,
                    lineStyle: { color: resolveToneColor(theme, th.tone ?? 'warn'), type: 'dashed', width: 1.2 },
                    label: { formatter: th.label, color: resolveToneColor(theme, th.tone ?? 'warn'), fontSize: 10, position: 'insideEndTop' },
                  })),
                },
              }
            : {}),
        },
      ],
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [maxSize, paletteKey, validPoints, xLog, xName, yName, yThresholds]);

  const table = validPoints.length > 0 ? (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            <Th align="right">{xName}</Th>
            <Th align="right">{yName}</Th>
          </tr>
        </THead>
        <TBody>
          {validPoints.map(p => (
            <Tr key={p.key} onClick={onPointClick ? () => onPointClick(p.key) : undefined}>
              <Td className="max-w-[200px] truncate">{p.label}</Td>
              <Td align="right" className="tabular-nums">{formatStatValue(p.x)}</Td>
              <Td align="right" className="tabular-nums">{formatStatValue(p.y)}</Td>
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (validPoints.length === 0) {
    return (
      <div className="flex items-center justify-center text-xs text-dim" style={{ height }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (pick.enabled ? t('chart.brushHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={height}
        ariaLabel={ariaLabel}
        scatterSelection={scatterSelection}
        onMark={(_s, dataIndex, _dt, shift) => {
          const p = validPoints[dataIndex];
          if (!p) return;
          if (!shift && onPointClick) {
            onPointClick(p.key);
            return;
          }
          if (pick.enabled) {
            pick.select({ key: p.key, label: p.label, detail: p.detail ?? `${xName} ${formatStatValue(p.x)} · ${yName} ${formatStatValue(p.y)}` }, shift);
          }
        }}
      />
    </InteractiveChartFrame>
  );
}

export interface HeatmapCell {
  x: number;
  y: number;
  status: 'ok' | 'warn' | 'bad' | 'neutral';
  label?: string;
  detail?: string;
}

/** Interactive status matrix heatmap (e.g. Device x Check) with click filter, Ask Picus, and table toggle. */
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
  onCellClick?: (x: number, y: number) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`heat:${sourceKey}`);
  const computedHeight = height ?? Math.max(160, Math.min(360, yLabels.length * 26 + 64));

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const colorOf = (status: HeatmapCell['status']) => resolveToneColor(theme, status);
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        position: 'top',
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        formatter: (params: { dataIndex?: number }) => {
          const cell = cells[params.dataIndex ?? -1];
          if (!cell) return '';
          const titleLine = `${escapeHtml(yLabels[cell.y] ?? '')} × ${escapeHtml(xLabels[cell.x] ?? '')}`;
          const info = cell.detail ?? cell.label ?? cell.status;
          return `<strong>${titleLine}</strong><br/>${escapeHtml(info)}`;
        },
      },
      grid: { top: 10, left: 108, right: 12, bottom: 52, containLabel: false },
      xAxis: {
        type: 'category',
        data: xLabels,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 10, rotate: xLabels.length > 6 ? 25 : 0, width: 72, overflow: 'truncate' },
      },
      yAxis: {
        type: 'category',
        data: yLabels,
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: 96, overflow: 'truncate' },
      },
      series: [
        {
          name: ariaLabel,
          type: 'heatmap',
          data: cells.map(cell => ({
            value: [cell.x, cell.y, 1],
            itemStyle: { color: colorOf(cell.status), borderColor: theme.panel, borderWidth: 2 },
          })),
        },
      ],
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ariaLabel, cells, paletteKey, xLabels, yLabels]);

  const cellMap = useMemo(() => {
    const map = new Map<string, HeatmapCell>();
    for (const c of cells) map.set(`${c.x}:${c.y}`, c);
    return map;
  }, [cells]);

  const table = xLabels.length > 0 && yLabels.length > 0 ? (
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
    return <div className="flex items-center justify-center text-xs text-dim" style={{ height: 120 }}>{t('chart.noData')}</div>;
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (onCellClick && pick.enabled ? t('chart.pickHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={computedHeight}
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

function formatOffsetMs(ms: number): string {
  if (!Number.isFinite(ms)) return '—';
  const abs = Math.abs(ms);
  if (abs < 1000) return `${Math.round(ms)}ms`;
  if (abs < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  return `${(ms / 60_000).toFixed(1)}m`;
}

/** Interactive Gantt / step execution waterfall chart with click focus, Ask Picus, and table toggle. */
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
  onRowClick?: (key: string) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`waterfall:${sourceKey}`);
  const computedHeight = height ?? Math.max(150, Math.min(360, rows.length * 26 + 44));

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    const reversed = [...rows].reverse();
    const offsets = reversed.map(r => Math.max(0, r.startMs - originMs));
    const durations = reversed.map(r => ({
      value: Math.max(1, r.endMs - r.startMs),
      itemStyle: { color: resolveToneColor(theme, r.tone ?? 'accent'), borderRadius: 2 },
    }));
    const maxEnd = Math.max(1000, ...reversed.map(r => Math.max(0, r.endMs - originMs)));

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow', shadowStyle: { color: theme.panel2, opacity: 0.35 } },
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        formatter: (params: unknown) => {
          const first = Array.isArray(params) ? params[0] : params;
          const revIdx = (first as { dataIndex?: number })?.dataIndex ?? -1;
          const row = reversed[revIdx];
          if (!row) return '';
          const dur = Math.max(0, row.endMs - row.startMs);
          const off = Math.max(0, row.startMs - originMs);
          const extraText = row.detail ? `<br/>${escapeHtml(row.detail)}` : '';
          return `<strong>${escapeHtml(row.label)}</strong><br/>+${formatOffsetMs(off)} · ${formatOffsetMs(dur)}${extraText}`;
        },
      },
      grid: { top: 8, left: 118, right: 16, bottom: 26, containLabel: false },
      xAxis: {
        type: 'value',
        max: maxEnd,
        axisLine: { lineStyle: { color: theme.line } },
        axisTick: { show: false },
        axisLabel: { color: theme.dim, fontSize: 10, formatter: (val: number) => `+${formatOffsetMs(val)}` },
        splitLine: { lineStyle: { color: theme.line, type: 'dashed' } },
      },
      yAxis: {
        type: 'category',
        data: reversed.map(r => r.label),
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: { color: theme.muted, fontSize: 11, width: 106, overflow: 'truncate' },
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
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ariaLabel, originMs, paletteKey, rows]);

  const table = rows.length > 0 ? (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            <Th align="right">Offset</Th>
            <Th align="right">Duration</Th>
          </tr>
        </THead>
        <TBody>
          {rows.map(row => (
            <Tr key={row.key} onClick={onRowClick ? () => onRowClick(row.key) : undefined}>
              <Td className="max-w-[200px] truncate">{row.label}</Td>
              <Td align="right" className="tabular-nums text-muted">+{formatOffsetMs(Math.max(0, row.startMs - originMs))}</Td>
              <Td align="right" className="tabular-nums">{formatOffsetMs(Math.max(0, row.endMs - row.startMs))}</Td>
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (rows.length === 0) {
    return <div className="flex items-center justify-center text-xs text-dim" style={{ height: 120 }}>{t('chart.noData')}</div>;
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (onRowClick && pick.enabled ? t('chart.pickHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={computedHeight}
        className={onRowClick || pick.enabled ? 'cursor-pointer' : undefined}
        ariaLabel={ariaLabel}
        onMark={(_s, revIdx, _dt, shift) => {
          const row = rows[rows.length - 1 - revIdx];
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
  );
}

/** Interactive Sankey flow chart (e.g. upstream -> service -> downstream) with hover focus and table toggle. */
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
  onNodeClick,
}: {
  sourceKey: string;
  nodes: { name: string; tone?: Tone }[];
  links: { source: string; target: string; value: number; tone?: Tone; detail?: string }[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  onNodeClick?: (name: string) => void;
}) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const pick = useChartPick(`sankey:${sourceKey}`);

  const option = useMemo<EChartsCoreOption>(() => {
    const theme = readChartTheme();
    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.text },
      tooltip: {
        trigger: 'item',
        backgroundColor: theme.panel,
        borderColor: theme.lineStrong,
        borderWidth: 1,
        textStyle: { color: theme.text, fontSize: 12 },
        formatter: (params: { dataType?: string; dataIndex?: number; name?: string }) => {
          if (params.dataType === 'edge') {
            const l = links[params.dataIndex ?? -1];
            if (!l) return '';
            return `<strong>${escapeHtml(l.source)} → ${escapeHtml(l.target)}</strong><br/>${escapeHtml(l.detail ?? formatStatValue(l.value))}`;
          }
          return escapeHtml(params.name ?? '');
        },
      },
      series: [
        {
          type: 'sankey',
          left: 12,
          right: 110,
          top: 10,
          bottom: 10,
          emphasis: { focus: 'adjacency' },
          lineStyle: { color: 'source', curveness: 0.45, opacity: 0.35 },
          label: { color: theme.text, fontSize: 11 },
          data: nodes.map((n, idx) => ({
            name: n.name,
            itemStyle: { color: resolveToneColor(theme, n.tone, idx), borderWidth: 0 },
          })),
          links: links.map(l => ({
            source: l.source,
            target: l.target,
            value: Math.max(0.001, l.value),
            ...(l.tone ? { lineStyle: { color: resolveToneColor(theme, l.tone), opacity: 0.45 } } : {}),
          })),
        },
      ],
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [links, nodes, paletteKey]);

  const table = links.length > 0 ? (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>Source</Th>
            <Th>Target</Th>
            <Th align="right">Flow</Th>
          </tr>
        </THead>
        <TBody>
          {links.map((l, i) => (
            <Tr key={`${l.source}-${l.target}-${i}`} onClick={onNodeClick ? () => onNodeClick(l.target) : undefined}>
              <Td>{l.source}</Td>
              <Td>{l.target}</Td>
              <Td align="right" className="tabular-nums">{l.detail ?? formatStatValue(l.value)}</Td>
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (!nodes.length || !links.length) {
    return <div className="flex items-center justify-center text-xs text-dim" style={{ height: 140 }}>{t('chart.noData')}</div>;
  }

  return (
    <InteractiveChartFrame
      title={title}
      hint={hint ?? (onNodeClick && pick.enabled ? t('chart.pickHint') : undefined)}
      extra={extra}
      showTableToggle={showTableToggle}
      table={table}
    >
      <EChart
        option={option}
        height={height}
        className={onNodeClick || pick.enabled ? 'cursor-pointer' : undefined}
        ariaLabel={ariaLabel}
        onMark={(_s, dataIndex, dataType, shift) => {
          if (dataType === 'node') {
            const node = nodes[dataIndex];
            if (!node) return;
            if (!shift && onNodeClick) {
              onNodeClick(node.name);
              return;
            }
            if (pick.enabled) pick.select({ key: `node:${node.name}`, label: node.name, detail: ariaLabel }, shift);
          } else if (dataType === 'edge') {
            const l = links[dataIndex];
            if (l && pick.enabled) {
              pick.select({ key: `edge:${l.source}->${l.target}`, label: `${l.source} → ${l.target}`, detail: l.detail ?? formatStatValue(l.value) }, shift);
            }
          }
        }}
      />
    </InteractiveChartFrame>
  );
}
