import { useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import {
  axisCrossPointer,
  baseTooltipOption,
  buildTooltipHtml,
  formatStatValue,
  resolveToneColor,
  resolveToneSoft,
  useChartHost,
} from './chartUtils';
import type { EChartsCoreOption } from './echartsCore';
import { useChartPick } from './useChartPick';
import { InteractiveChartFrame, selectionValue } from './InteractiveChartFrame';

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
          samples: picked.flatMap(p => [
            { key: p.key, series: xName || 'x', value: p.x },
            { key: p.key, series: yName || 'y', value: p.y },
          ]),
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
      const hideBottomLabels = spanY > 0 && (validQuadrant.yThreshold - minY) / spanY < 0.22;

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
        qArea(minX, validQuadrant.xThreshold, minY, validQuadrant.yThreshold, validQuadrant.labels?.bottomLeft, validQuadrant.tones?.bottomLeft ?? 'ok', 'insideBottomLeft', hideBottomLabels),
        qArea(validQuadrant.xThreshold, maxX, minY, validQuadrant.yThreshold, validQuadrant.labels?.bottomRight, validQuadrant.tones?.bottomRight ?? 'info', 'insideBottomRight', hideBottomLabels),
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
