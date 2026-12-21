import { useMemo, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { usePaletteKey } from '../useColorMode';
import { baseTooltipOption, buildTooltipHtml, contrastInk, formatStatValue, resolveToneColor, useChartHost } from './chartUtils';
import { EChart } from './EChart';
import type { EChartsCoreOption } from './echartsCore';
import { InteractiveChartFrame } from './InteractiveChartFrame';
import { useChartPick } from './useChartPick';

function useCellMap<T extends { x: number; y: number }>(cells: T[]) {
  return useMemo(() => {
    const map = new Map<string, T>();
    for (const cell of cells) map.set(`${cell.x}:${cell.y}`, cell);
    return map;
  }, [cells]);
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

  const cellMap = useCellMap(cells);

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

  const cellMap = useCellMap(cells);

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
