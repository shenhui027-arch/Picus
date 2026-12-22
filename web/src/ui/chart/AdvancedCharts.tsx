import { ChevronRight, LayoutGrid, PieChart } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from '../Badge';
import { Segmented } from '../Segmented';
import { Table, TBody, Td, Th, THead, Tr } from '../Table';
import { usePaletteKey } from '../useColorMode';
import { EChart } from './EChart';
import {
  baseTooltipOption,
  buildTooltipHtml,
  contrastInk,
  formatStatValue,
  hexWithAlpha,
  resolveCategoryColor,
  useChartHost,
} from './chartUtils';
import type { EChartsCoreOption } from './echartsCore';
import { InteractiveChartFrame } from './InteractiveChartFrame';
import { useChartPick } from './useChartPick';

export interface FunnelStage {
  key: string;
  label: string;
  value: number | null;
  tone?: Tone;
  color?: string;
  detail?: string;
}

export interface FunnelChartProps {
  sourceKey: string;
  stages: FunnelStage[];
  mode?: 'conversion' | 'compression';
  unit?: string;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onStageClick?: (key: string, index: number) => void;
}

function formatStageDelta(prev: number | null, curr: number | null, mode: 'conversion' | 'compression'): string {
  if (prev === null || curr === null || !Number.isFinite(prev) || !Number.isFinite(curr) || prev <= 0) return '—';
  const ratio = curr / prev;
  if (mode === 'compression') {
    const reduction = (1 - ratio) * 100;
    const sign = reduction > 0 ? '-' : reduction < 0 ? '+' : '';
    return `${sign}${Math.abs(reduction).toFixed(1).replace(/\.0$/, '')}%`;
  }
  return `${(ratio * 100).toFixed(1).replace(/\.0$/, '')}%`;
}

/** Interactive funnel chart with adjacent conversion/compression labels, drilldown, and table view. */
export function FunnelChart({
  sourceKey,
  stages,
  mode = 'conversion',
  unit = '',
  height = 240,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onStageClick,
}: FunnelChartProps) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`funnel:${sourceKey}`);
  const narrow = containerWidth > 0 && containerWidth < 460;

  const usableStages = useMemo(
    () => stages.filter(s => s.value !== null && Number.isFinite(s.value) && s.value >= 0),
    [stages],
  );
  const topVal = stages[0]?.value ?? null;

  const option = useMemo<EChartsCoreOption>(() => {
    const data = usableStages.map((stage, idx) => {
      const origIdx = stages.indexOf(stage);
      const prev = origIdx > 0 ? stages[origIdx - 1]?.value ?? null : null;
      const rate = origIdx > 0 ? formatStageDelta(prev, stage.value, mode) : null;
      const stageColor = resolveCategoryColor(theme, stage.tone, stage.color, idx);
      return {
        name: stage.label,
        value: stage.value ?? 0,
        _stageKey: stage.key,
        _origIdx: origIdx,
        _rate: rate,
        itemStyle: {
          color: stageColor,
          borderColor: theme.panel,
          borderWidth: 2,
        },
        ...(narrow ? { label: { color: contrastInk(stageColor, theme) } } : {}),
      };
    });

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'item',
        formatter: (params: { dataIndex?: number }) => {
          const item = usableStages[params.dataIndex ?? -1];
          if (!item) return '';
          const origIdx = stages.indexOf(item);
          const prev = origIdx > 0 ? stages[origIdx - 1]?.value ?? null : null;
          const rows: { color?: string; label: string; value: string; muted?: boolean }[] = [
            {
              label: t('chart.count'),
              value: `${formatStatValue(item.value)}${unit ? ` ${unit}` : ''}`,
              color: resolveCategoryColor(theme, item.tone, item.color, params.dataIndex ?? 0),
            },
          ];
          if (origIdx > 0) {
            rows.push({
              label: t(mode === 'compression' ? 'chart.compressionRate' : 'chart.conversionRate'),
              value: formatStageDelta(prev, item.value, mode),
            });
          }
          if (topVal !== null && topVal > 0 && item.value !== null) {
            rows.push({
              label: t('chart.vsTop'),
              value: `${((item.value / topVal) * 100).toFixed(1).replace(/\.0$/, '')}%`,
            });
          }
          if (item.detail) {
            rows.push({ label: '', value: item.detail, muted: true });
          }
          return buildTooltipHtml(theme, item.label, rows);
        },
      }),
      series: [
        {
          name: ariaLabel,
          type: 'funnel',
          sort: 'none',
          left: narrow ? '6%' : '8%',
          right: narrow ? '6%' : '26%',
          top: 10,
          bottom: 10,
          minSize: '12%',
          maxSize: '100%',
          gap: 3,
          label: {
            show: true,
            position: narrow ? 'inside' : 'right',
            color: narrow ? theme.text : theme.muted,
            fontSize: 11,
            formatter: (params: { dataIndex?: number }) => {
              const stage = usableStages[params.dataIndex ?? -1];
              if (!stage) return '';
              const origIdx = stages.indexOf(stage);
              const prev = origIdx > 0 ? stages[origIdx - 1]?.value ?? null : null;
              const rate = origIdx > 0 ? formatStageDelta(prev, stage.value, mode) : null;
              const count = `${formatStatValue(stage.value)}${unit ? ` ${unit}` : ''}`;
              if (narrow) return rate && rate !== '—' ? `${stage.label} (${rate})` : stage.label;
              return rate && rate !== '—' ? `${stage.label}  ${count} (${rate})` : `${stage.label}  ${count}`;
            },
          },
          labelLine: {
            show: !narrow,
            length: 10,
            lineStyle: { color: theme.lineStrong },
          },
          emphasis: { itemStyle: { opacity: 0.9 } },
          data,
        },
      ],
    };
  }, [ariaLabel, mode, narrow, stages, t, theme, topVal, unit, usableStages]);

  const renderTable = stages.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{t('chart.stage')}</Th>
            <Th align="right">{unit || t('chart.count')}</Th>
            <Th align="right">{t(mode === 'compression' ? 'chart.compressionRate' : 'chart.conversionRate')}</Th>
            <Th align="right">{t('chart.vsTop')}</Th>
          </tr>
        </THead>
        <TBody>
          {stages.map((stage, idx) => {
            const prev = idx > 0 ? stages[idx - 1]?.value ?? null : null;
            const topShare =
              topVal !== null && topVal > 0 && stage.value !== null && Number.isFinite(stage.value)
                ? `${((stage.value / topVal) * 100).toFixed(1).replace(/\.0$/, '')}%`
                : '—';
            return (
              <Tr key={stage.key} onClick={onStageClick ? () => onStageClick(stage.key, idx) : undefined}>
                <Td className="max-w-[200px] truncate">{stage.label}</Td>
                <Td align="right" className="tabular-nums">{formatStatValue(stage.value)}</Td>
                <Td align="right" className="tabular-nums text-muted">
                  {idx === 0 ? '—' : formatStageDelta(prev, stage.value, mode)}
                </Td>
                <Td align="right" className="tabular-nums text-muted">{topShare}</Td>
              </Tr>
            );
          })}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (usableStages.length === 0) {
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
        hint={hint ?? ((onStageClick || pick.enabled) ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={height}
          ariaLabel={ariaLabel}
          syncGroup={syncGroup}
          skeletonVariant="funnel"
          className={onStageClick || pick.enabled ? 'cursor-pointer' : undefined}
          onMark={(_s, dataIndex, _dt, shift) => {
            const stage = usableStages[dataIndex];
            if (!stage) return;
            const origIdx = stages.indexOf(stage);
            if (!shift && onStageClick) {
              onStageClick(stage.key, origIdx);
              return;
            }
            if (pick.enabled) {
              pick.select(
                {
                  key: stage.key, unit, samples: [{ series: stage.label, value: stage.value }],
                  label: `${ariaLabel} · ${stage.label}`,
                  detail: stage.detail ?? `${formatStatValue(stage.value)}${unit ? ` ${unit}` : ''}`,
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

export interface RadarDimension {
  key: string;
  label: string;
  max: number;
  unit?: string;
}

export interface RadarSeries {
  key: string;
  name: string;
  values: (number | null)[];
  tone?: Tone;
  color?: string;
  area?: boolean;
  dashed?: boolean;
}

export interface RadarCompareChartProps {
  sourceKey: string;
  dimensions: RadarDimension[];
  series: RadarSeries[];
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showLegend?: boolean;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onSeriesClick?: (key: string, index: number) => void;
}

/** ECharts closes missing radar vertices at zero. Show the interactive table for incomplete samples. */
export function RadarCompareChart({
  sourceKey,
  dimensions,
  series,
  height = 260,
  ariaLabel,
  title,
  hint,
  extra,
  showLegend = true,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onSeriesClick,
}: RadarCompareChartProps) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme, containerWidth } = useChartHost(paletteKey);
  const pick = useChartPick(`radar:${sourceKey}`);
  const narrow = containerWidth > 0 && containerWidth < 460;

  const option = useMemo<EChartsCoreOption>(() => {
    const indicators = dimensions.map((dim, dIdx) => {
      const colMax = series.reduce((acc, s) => {
        const v = s.values[dIdx];
        return typeof v === 'number' && Number.isFinite(v) ? Math.max(acc, v) : acc;
      }, 0);
      return {
        name: dim.label,
        max: Number.isFinite(dim.max) && dim.max > 0 ? dim.max : Math.max(1, colMax),
      };
    });

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.muted },
      tooltip: baseTooltipOption(theme, {
        trigger: 'item',
        formatter: (params: { dataIndex?: number }) => {
          const item = series[params.dataIndex ?? -1];
          if (!item) return '';
          const color = resolveCategoryColor(theme, item.tone, item.color, params.dataIndex ?? 0);
          return buildTooltipHtml(
            theme,
            item.name,
            dimensions.map((dim, dIdx) => {
              const v = item.values[dIdx];
              const isMissing = v === null || v === undefined || !Number.isFinite(v);
              return {
                color: isMissing ? undefined : color,
                label: dim.label,
                value: isMissing ? t('chart.missing') : `${formatStatValue(v)}${dim.unit ? ` ${dim.unit}` : ''}`,
                muted: isMissing,
              };
            }),
          );
        },
      }),
      ...(showLegend
        ? {
            legend: {
              bottom: 0,
              itemWidth: 12,
              itemHeight: 8,
              itemGap: 12,
              textStyle: { color: theme.muted, fontSize: 11 },
            },
          }
        : {}),
      radar: {
        indicator: indicators,
        radius: narrow ? '56%' : '64%',
        center: ['50%', showLegend ? '45%' : '50%'],
        axisName: { color: theme.muted, fontSize: 11 },
        axisLine: { lineStyle: { color: theme.gridLine ?? theme.line } },
        splitLine: { lineStyle: { color: theme.gridLine ?? theme.line, type: 'dashed' } },
        splitArea: { show: false },
      },
      series: [
        {
          name: ariaLabel,
          type: 'radar',
          symbolSize: 5,
          data: series.map((s, idx) => {
            const color = resolveCategoryColor(theme, s.tone, s.color, idx);
            const useArea = s.area ?? idx === 0;
            return {
              name: s.name,
              value: dimensions.map((_, dIdx) => s.values[dIdx]!),
              itemStyle: { color },
              lineStyle: {
                color,
                width: 2,
                ...(s.dashed ? { type: 'dashed' } : {}),
              },
              ...(useArea ? { areaStyle: { color: hexWithAlpha(color, 0.14) } } : {}),
            };
          }),
        },
      ],
    };
  }, [ariaLabel, dimensions, narrow, series, showLegend, t, theme]);

  const chooseSeries = (index: number, shift: boolean) => {
    const item = series[index];
    if (!item) return;
    if (!shift && onSeriesClick) return onSeriesClick(item.key, index);
    if (!pick.enabled) return;
    const detail = dimensions.map((d, i) => {
      const value = item.values[i];
      return `${d.label}: ${Number.isFinite(value) ? `${value}${d.unit ? ' ' + d.unit : ''}` : t('chart.missing')}`;
    }).join(' · ');
    pick.select({ key: item.key,
      samples: dimensions.map((d, i) => ({ series: d.label, unit: d.unit, value: item.values[i] ?? null })), label: `${ariaLabel} · ${item.name}`, detail }, shift);
  };
  const renderTable = dimensions.length > 0 && series.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{t('chart.dimension')}</Th>
            {series.map((s, idx) => (
              <Th key={s.key} align="right">
                {onSeriesClick || pick.enabled ? (
                  <button type="button" className="cursor-pointer text-accent-fg hover:underline"
                    aria-pressed={pick.items.some(item => item.key === s.key)}
                    onClick={e => chooseSeries(idx, e.shiftKey)}
                    onContextMenu={e => { if (e.altKey && pick.enabled) { e.preventDefault(); pick.clear(); } }}>
                    {s.name}
                  </button>
                ) : s.name}
              </Th>
            ))}
          </tr>
        </THead>
        <TBody>
          {dimensions.map((dim, dIdx) => (
            <Tr key={dim.key}>
              <Td className="max-w-[180px] truncate font-medium">
                {dim.label}
                {dim.unit && <span className="ml-1 text-dim">({dim.unit})</span>}
              </Td>
              {series.map(s => (
                <Td key={s.key} align="right" className="tabular-nums">
                  {Number.isFinite(s.values[dIdx]) ? formatStatValue(s.values[dIdx]) : <span aria-label={t('chart.missing')}>—</span>}
                </Td>
              ))}
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  if (dimensions.length === 0 || series.length === 0) {
    return (
      <div ref={hostRef} className="flex items-center justify-center text-xs text-dim" style={{ height }}>
        {emptyText ?? t('chart.noData')}
      </div>
    );
  }

  const incomplete = series.some(s => dimensions.some((_, i) => !Number.isFinite(s.values[i])));
  if (dimensions.length < 3 || incomplete) {
    return (
      <div ref={hostRef} className="min-w-0">
        <InteractiveChartFrame title={title} hint={dimensions.length < 3 ? t('chart.insufficientDims') : hint} extra={extra} showTableToggle={false}>
          {renderTable?.()}
        </InteractiveChartFrame>
      </div>
    );
  }

  return (
    <div ref={hostRef} className="min-w-0">
      <InteractiveChartFrame
        title={title}
        hint={hint ?? ((onSeriesClick || pick.enabled) ? t('chart.pickHint') : undefined)}
        extra={extra}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        <EChart
          option={option}
          height={height}
          ariaLabel={ariaLabel}
          syncGroup={syncGroup}
          skeletonVariant="radar"
          className={onSeriesClick || pick.enabled ? 'cursor-pointer' : undefined}
          onMark={(_s, dataIndex, _dt, shift) => chooseSeries(dataIndex, shift)}
        />
      </InteractiveChartFrame>
    </div>
  );
}

export interface HierarchyNode {
  key: string;
  name: string;
  value?: number;
  children?: HierarchyNode[];
  tone?: Tone;
  color?: string;
  detail?: string;
}

export interface HierarchyTreemapChartProps {
  sourceKey: string;
  nodes: HierarchyNode[];
  defaultView?: 'treemap' | 'sunburst';
  allowToggle?: boolean;
  unit?: string;
  height?: number;
  ariaLabel: string;
  title?: ReactNode;
  hint?: ReactNode;
  extra?: ReactNode;
  showTableToggle?: boolean;
  syncGroup?: string;
  emptyText?: string;
  onNodeClick?: (key: string, node: HierarchyNode) => void;
}

function nodeTotal(node: HierarchyNode): number {
  if (typeof node.value === 'number' && Number.isFinite(node.value) && node.value > 0) return node.value;
  if (!node.children?.length) return 0;
  return node.children.reduce((sum, child) => sum + nodeTotal(child), 0);
}

function findNodePath(nodes: HierarchyNode[], keyPath: string[]): HierarchyNode[] {
  const result: HierarchyNode[] = [];
  let level = nodes;
  for (const key of keyPath) {
    const found = level.find(n => n.key === key);
    if (!found?.children?.length) break;
    result.push(found);
    level = found.children ?? [];
  }
  return result;
}

function flattenNodes(nodes: HierarchyNode[], prefix = ''): { node: HierarchyNode; path: string; value: number; depth: number }[] {
  const rows: { node: HierarchyNode; path: string; value: number; depth: number }[] = [];
  for (const node of nodes) {
    const path = prefix ? `${prefix} / ${node.name}` : node.name;
    rows.push({ node, path, value: nodeTotal(node), depth: prefix ? prefix.split(' / ').length : 0 });
    if (node.children?.length) rows.push(...flattenNodes(node.children, path));
  }
  return rows;
}

/** Interactive hierarchy chart with one-click Treemap <-> Sunburst switching, breadcrumb drilldown, and data table. */
export function HierarchyTreemapChart({
  sourceKey,
  nodes,
  defaultView = 'treemap',
  allowToggle = true,
  unit = '',
  height = 260,
  ariaLabel,
  title,
  hint,
  extra,
  showTableToggle = true,
  syncGroup,
  emptyText,
  onNodeClick,
}: HierarchyTreemapChartProps) {
  const { t } = useTranslation('ui');
  const paletteKey = usePaletteKey();
  const { hostRef, theme } = useChartHost(paletteKey);
  const pick = useChartPick(`hierarchy:${sourceKey}`);
  const [view, setView] = useState<'treemap' | 'sunburst'>(defaultView);
  const [focusKeys, setFocusKeys] = useState<string[]>([]);

  const crumbs = useMemo(() => findNodePath(nodes, focusKeys), [focusKeys, nodes]);
  const activeNodes = crumbs.length > 0 ? crumbs[crumbs.length - 1].children ?? [crumbs[crumbs.length - 1]] : nodes;
  const activeTotal = useMemo(() => activeNodes.reduce((sum, n) => sum + nodeTotal(n), 0), [activeNodes]);
  const nodeByKey = useMemo(() => {
    const map = new Map<string, { node: HierarchyNode; path: string[] }>();
    const visit = (list: HierarchyNode[], parents: string[]) => {
      for (const node of list) {
        const path = [...parents, node.key];
        map.set(node.key, { node, path });
        if (node.children?.length) visit(node.children, path);
      }
    };
    visit(nodes, []);
    return map;
  }, [nodes]);

  const option = useMemo<EChartsCoreOption>(() => {
    const decorate = (list: HierarchyNode[], depth: number, parentColor?: string): Record<string, unknown>[] =>
      list.map((node, idx) => {
        const baseColor = depth === 0
          ? resolveCategoryColor(theme, node.tone, node.color, idx)
          : (node.color ?? (node.tone ? resolveCategoryColor(theme, node.tone, undefined, idx) : parentColor));
        const fillColor = baseColor ? hexWithAlpha(baseColor, Math.max(0.55, 1 - depth * 0.14)) : undefined;
        const val = nodeTotal(node);
        return {
          name: node.name,
          value: val,
          _key: node.key,
          itemStyle: {
            color: fillColor,
            borderColor: theme.panel,
            borderWidth: depth === 0 ? 2 : 1,
          },
          label: { color: fillColor ? contrastInk(fillColor, theme) : theme.text },
          ...(node.children?.length ? { children: decorate(node.children, depth + 1, baseColor) } : {}),
        };
      });

    const data = decorate(activeNodes, 0);
    const total = Math.max(activeTotal, 0);

    return {
      textStyle: { fontFamily: theme.fontSans, color: theme.text },
      tooltip: baseTooltipOption(theme, {
        trigger: 'item',
        formatter: (params: { name?: string; value?: unknown; treePathInfo?: { name?: string }[] }) => {
          const val = typeof params.value === 'number' ? params.value : Number(params.value);
          const path = params.treePathInfo
            ?.map(p => p.name)
            .filter((n): n is string => Boolean(n))
            .join(' / ');
          const share = total > 0 && Number.isFinite(val) ? `${((val / total) * 100).toFixed(1).replace(/\.0$/, '')}%` : '—';
          return buildTooltipHtml(theme, path || params.name || ariaLabel, [
            { label: unit || t('chart.count'), value: formatStatValue(val) },
            { label: t('chart.share'), value: share },
          ]);
        },
      }),
      series: [
        view === 'treemap'
          ? {
              name: ariaLabel,
              type: 'treemap',
              left: 0,
              right: 0,
              top: 0,
              bottom: 0,
              roam: false,
              nodeClick: false,
              breadcrumb: { show: false },
              label: { show: true, color: theme.text, fontSize: 11, formatter: '{b}' },
              upperLabel: { show: false },
              levels: [
                { itemStyle: { borderColor: theme.panel, borderWidth: 2, gapWidth: 2 } },
                { itemStyle: { borderColor: theme.panel, borderWidth: 1, gapWidth: 1 } },
              ],
              data,
            }
          : {
              name: ariaLabel,
              type: 'sunburst',
              radius: ['16%', '92%'],
              nodeClick: false,
              sort: undefined,
              emphasis: { focus: 'ancestor' },
              itemStyle: { borderColor: theme.panel, borderWidth: 1.5 },
              label: { color: theme.text, fontSize: 10, rotate: 'radial', minAngle: 12 },
              data,
            },
      ],
    };
  }, [activeNodes, activeTotal, ariaLabel, t, theme, unit, view]);

  const flatRows = useMemo(() => flattenNodes(activeNodes), [activeNodes]);

  const renderTable = flatRows.length > 0 ? () => (
    <div className="max-h-[260px] overflow-auto rounded-[var(--picus-radius)] border border-line">
      <Table aria-label={ariaLabel} className="text-xs">
        <THead>
          <tr>
            <Th>{ariaLabel}</Th>
            <Th align="right">{unit || t('chart.count')}</Th>
            <Th align="right">{t('chart.share')}</Th>
          </tr>
        </THead>
        <TBody>
          {flatRows.map(row => (
            <Tr key={row.node.key} onClick={onNodeClick ? () => onNodeClick(row.node.key, row.node) : undefined}>
              <Td className="max-w-[260px] truncate">{row.path}</Td>
              <Td align="right" className="tabular-nums">{formatStatValue(row.value)}</Td>
              <Td align="right" className="tabular-nums text-muted">
                {activeTotal > 0 ? `${((row.value / activeTotal) * 100).toFixed(1).replace(/\.0$/, '')}%` : '—'}
              </Td>
            </Tr>
          ))}
        </TBody>
      </Table>
    </div>
  ) : undefined;

  const toggleExtra = allowToggle ? (
    <Segmented
      size="xs"
      label={t('chart.hierarchyView')}
      value={view}
      onChange={setView}
      options={[
        { value: 'treemap', label: <LayoutGrid size={13} aria-label={t('chart.treemap')} /> },
        { value: 'sunburst', label: <PieChart size={13} aria-label={t('chart.sunburst')} /> },
      ]}
    />
  ) : null;

  if (nodes.length === 0 || activeTotal <= 0) {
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
        hint={hint ?? t('chart.pickHint')}
        extra={(extra || toggleExtra) ? <div className="flex items-center gap-1.5">{toggleExtra}{extra}</div> : undefined}
        showTableToggle={showTableToggle}
        renderTable={renderTable}
      >
        {crumbs.length > 0 && (
          <nav aria-label={ariaLabel} className="mb-1.5 flex flex-wrap items-center gap-1 text-[11px] text-muted">
            <button
              type="button"
              onClick={() => setFocusKeys([])}
              className="rounded px-1 py-0.5 hover:bg-panel-2 hover:text-fg"
            >
              {t('chart.all')}
            </button>
            {crumbs.map((crumb, idx) => (
              <span key={crumb.key} className="inline-flex items-center gap-1">
                <ChevronRight size={11} aria-hidden className="text-dim" />
                <button
                  type="button"
                  onClick={() => setFocusKeys(focusKeys.slice(0, idx + 1))}
                  className={`rounded px-1 py-0.5 hover:bg-panel-2 hover:text-fg ${idx === crumbs.length - 1 ? 'font-medium text-fg' : ''}`}
                >
                  {crumb.name}
                </button>
              </span>
            ))}
          </nav>
        )}
        <EChart
          option={option}
          height={height}
          ariaLabel={ariaLabel}
          syncGroup={syncGroup}
          skeletonVariant={view === 'sunburst' ? 'donut' : 'treemap'}
          className="cursor-pointer"
          onMark={(_s, _dataIndex, _dt, shift, data) => {
            const key = (data as { _key?: string } | undefined)?._key;
            const target = key ? nodeByKey.get(key) : undefined;
            if (!target) return;
            const candidate = target.node;
            if (!shift && candidate.children?.length && !crumbs.includes(candidate)) {
              setFocusKeys(target.path);
              onNodeClick?.(candidate.key, candidate);
              return;
            }
            if (!shift && onNodeClick) {
              onNodeClick(candidate.key, candidate);
              return;
            }
            if (pick.enabled) {
              pick.select(
                {
                  key: candidate.key, unit, samples: [{ series: candidate.name, value: nodeTotal(candidate) }],
                  label: `${ariaLabel} · ${candidate.name}`,
                  detail: candidate.detail ?? `${formatStatValue(nodeTotal(candidate))}${unit ? ` ${unit}` : ''}`,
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
