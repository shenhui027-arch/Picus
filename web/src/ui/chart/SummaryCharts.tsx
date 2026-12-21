import { useMemo, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import {
  baseTooltipOption,
  buildTooltipHtml,
  contrastInk,
  estimateMaxLabelWidth,
  formatOffsetMs,
  formatStatValue,
  resolveCategoryColor,
  resolveToneColor,
  useChartHost,
} from './chartUtils';
import type { EChartsCoreOption } from './echartsCore';
import { useChartPick } from './useChartPick';
import { InteractiveChartFrame, selectionValue } from './InteractiveChartFrame';

export { InteractiveChartFrame } from './InteractiveChartFrame';
export {
  type TrendAggregate,
  type TrendSeries,
  type TrendRibbon,
  type TrendAxisOption,
  type TrendMarkArea,
  type TrendMarkLine,
  resolveTrendAggregate,
  aggregateTrendRange,
  TrendComboChart,
} from './TrendComboChart';
export {
  type BubblePoint,
  type ScatterThreshold,
  type QuadrantLabels,
  type QuadrantTones,
  BubbleScatterChart,
  type QuadrantScatterChartProps,
  QuadrantScatterChart,
} from './ScatterCharts';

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
              const samples = stackedSeries?.length
                ? stackedSeries.map((seg, i) => ({ series: seg.name, value: item.values?.[i] ?? null }))
                : [{ series: item.label, value: item.value ?? null }];
              pick.select({ key: item.key, unit, samples, label: `${ariaLabel} · ${item.label}`, detail }, shift);
            }
          }}
        />
      </InteractiveChartFrame>
    </div>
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
                { key: `${cell.x}:${cell.y}`, unit: valueUnit,
                  samples: mode === 'continuous' ? [{ series: ariaLabel, value: cell.value ?? null }] : undefined,
                  label: `${yLabels[cell.y] ?? ''} · ${xLabels[cell.x] ?? ''}`, detail },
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
              pick.select({ key: row.key, label: row.label, unit: 'ms',
                samples: [{ series: 'start', value: row.startMs }, { series: 'end', value: row.endMs }],
                detail: row.detail ?? formatOffsetMs(dur) }, shift);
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
                    pointKeys: [l.source, l.target], samples: [{ series: ariaLabel, value: l.value }],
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
