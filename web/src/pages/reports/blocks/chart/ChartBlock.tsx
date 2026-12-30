import { BarChart3, ExternalLink, History, Table as TableIcon } from 'lucide-react';
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useColorMode, usePaletteKey } from '../../../../ui/useColorMode';
import { useTimezone } from '../../../../lib/session';
import { dayKey, formatClock } from '../../../../lib/format';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, IconButton, Tooltip } from '../../../../ui';
import { cx } from '../../../../ui/cx';
import { EChart, type EChartProps } from '../../../../ui/chart/EChart';
import type { EChartsCoreOption, EChartsType } from '../../../../ui/chart/echartsCore';
import { useChartPick } from '../../../../ui/chart/useChartPick';
import { formatMetricValue, formatUnitLabel } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { useContainerWidth } from '../useNarrowWidth';
import { usePageRenderContext } from '../RichText';
import { useReportLinks } from '../LinkedReport';
import {
  compileChartOption,
  NARROW_CHART_WIDTH,
  resolveLineSeriesVisuals,
  safeExploreUrl,
  type ChartCompileLabels,
  type ChartDegradedInfo,
} from '../../../../ui/chart/buildOption';
import { ChartDataTable } from './ChartDataTable';
import { reportSelection, reportTitle } from './reportPick';
import { reportChartTheme, type ChartMode } from '../../../../ui/chart/reportChartTheme';

function FlatMiniSparkline({
  degraded,
  fallbackColor,
}: {
  degraded: ChartDegradedInfo;
  fallbackColor: string;
}) {
  const pts = (degraded.points ?? []).filter(
    (p): p is [number, number] => typeof p[0] === 'number' && typeof p[1] === 'number' && Number.isFinite(p[1]),
  );
  if (pts.length < 2) return null;
  const w = 120;
  const h = 24;
  const padX = 2;
  const padY = 4;
  const minT = pts[0][0];
  const maxT = pts[pts.length - 1][0];
  const spanT = Math.max(1, maxT - minT);
  const minV = degraded.minValue ?? Math.min(...pts.map(p => p[1]));
  const maxV = degraded.maxValue ?? Math.max(...pts.map(p => p[1]));
  const midV = (minV + maxV) / 2;
  const band = Math.max(Math.abs(midV) * 0.08, maxV - minV, 1e-6);
  const lo = midV - band / 2;
  const hi = midV + band / 2;
  const d = pts
    .map(([ts, v], i) => {
      const x = padX + ((ts - minT) / spanT) * (w - padX * 2);
      const y = padY + (1 - (v - lo) / (hi - lo)) * (h - padY * 2);
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`;
    })
    .join(' ');

  return (
    <svg
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      className="shrink-0 overflow-visible"
      aria-hidden="true"
    >
      <path
        d={d}
        fill="none"
        stroke={degraded.color ?? fallbackColor}
        strokeWidth="1.75"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function matchesCrossHighlightEntity(
  entity: string | null | undefined,
  candidate: string | undefined,
): boolean {
  const needle = typeof entity === 'string' ? entity.trim().toLowerCase() : '';
  const target = typeof candidate === 'string' ? candidate.trim().toLowerCase() : '';
  if (!needle || !target) return false;
  if (target === needle) return true;
  if (needle.length >= 2 && target.includes(needle)) return true;
  if (target.length >= 2 && needle.includes(target)) return true;
  return false;
}

export type ChartHighlightTarget =
  | { seriesName: string }
  | { seriesIndex: number; name: string }
  | { seriesIndex: number; dataIndex: number };

function categoryAxisLabels(option: EChartsCoreOption): string[] {
  const axes = [
    ...(Array.isArray(option.xAxis) ? option.xAxis : option.xAxis ? [option.xAxis] : []),
    ...(Array.isArray(option.yAxis) ? option.yAxis : option.yAxis ? [option.yAxis] : []),
  ];
  for (const axis of axes) {
    if (!axis || typeof axis !== 'object') continue;
    const typed = axis as { type?: string; data?: unknown[] };
    if (typed.type === 'category' && Array.isArray(typed.data)) {
      return typed.data.map(item => {
        if (typeof item === 'string') return item;
        if (item && typeof item === 'object' && 'value' in item && typeof item.value === 'string') return item.value;
        return '';
      });
    }
  }
  return [];
}

export function resolveChartHighlightTargets(
  option: EChartsCoreOption,
  highlightEntity: string | null | undefined,
): ChartHighlightTarget[] {
  if (!highlightEntity || !highlightEntity.trim()) return [];
  const rawSeries = Array.isArray(option.series) ? option.series : option.series ? [option.series] : [];
  const categories = categoryAxisLabels(option);
  const hasCategories = categories.length > 0;
  const targets: ChartHighlightTarget[] = [];

  for (const series of rawSeries) {
    if (!series || typeof series !== 'object') continue;
    const name = typeof (series as { name?: unknown }).name === 'string' ? (series as { name: string }).name : '';
    if (!name || (hasCategories && rawSeries.length === 1 && name === 'value')) continue;
    if (matchesCrossHighlightEntity(highlightEntity, name)) {
      targets.push({ seriesName: name });
    }
  }
  if (targets.length > 0) return targets;

  rawSeries.forEach((series, seriesIndex) => {
    if (!series || typeof series !== 'object') return;
    const items = (series as { data?: unknown }).data;
    if (!Array.isArray(items)) return;
    for (const item of items) {
      if (item && typeof item === 'object' && typeof (item as { name?: unknown }).name === 'string') {
        const name = (item as { name: string }).name;
        if (matchesCrossHighlightEntity(highlightEntity, name)) {
          targets.push({ seriesIndex, name });
        }
      }
    }
  });
  if (targets.length > 0) return targets;

  if (hasCategories && rawSeries.length > 0) {
    categories.forEach((label, dataIndex) => {
      if (!matchesCrossHighlightEntity(highlightEntity, label)) return;
      if (rawSeries[0]?.type === 'bar') {
        rawSeries.forEach((series, seriesIndex) => {
          if (series.data?.[dataIndex] != null) targets.push({ seriesIndex, dataIndex });
        });
      } else {
        targets.push({ seriesIndex: 0, dataIndex });
      }
    });
  }
  return targets;
}

export function applyChartCrossHighlight(
  chart: Pick<EChartsType, 'dispatchAction' | 'isDisposed'>,
  option: EChartsCoreOption,
  highlightEntity: string | null | undefined,
): void {
  if (chart.isDisposed()) return;
  chart.dispatchAction({ type: 'downplay' });
  for (const target of resolveChartHighlightTargets(option, highlightEntity)) {
    chart.dispatchAction({ type: 'highlight', ...target });
  }
}

export function extractHoveredEntityName(event: {
  seriesName?: unknown;
  name?: unknown;
  seriesType?: unknown;
}): string | null {
  const seriesName = typeof event.seriesName === 'string' ? event.seriesName.trim() : '';
  const itemName = typeof event.name === 'string' ? event.name.trim() : '';
  if (event.seriesType === 'pie' || event.seriesType === 'sankey' || event.seriesType === 'funnel') {
    return itemName || (seriesName && seriesName !== 'value' ? seriesName : null);
  }
  if (event.seriesType === 'bar' && (!seriesName || seriesName === 'value')) {
    return itemName || null;
  }
  if (seriesName && seriesName !== 'value') return seriesName;
  return itemName || null;
}

interface ChartBlockProps {
  frozen?: boolean;
  data: ChartBlockData;
  blockKey?: string;
  compact?: boolean;
  pickable?: boolean;
  timeSelection?: EChartProps['timeSelection'];
  scatterSelection?: EChartProps['scatterSelection'];
  onMark?: (rows: number[], shift: boolean) => void;
  highlightedRows?: ReadonlySet<number>;
  highlightEntity?: string | null;
  onHoverEntity?: (name: string | null) => void;
  viewMode?: 'chart' | 'table';
  onViewModeChange?: (mode: 'chart' | 'table') => void;
  hideToolbar?: boolean;
}

/** A saved reply needs no live configuration or data lookup to inspect its samples. */
export default function ChartBlock(props: ChartBlockProps) {
  const { timezone, exportMeta } = usePageRenderContext();
  return props.frozen
    ? <ChartContent {...props} timezone={timezone || exportMeta?.timezone || 'UTC'} />
    : <SiteChart {...props} />;
}

function SiteChart(props: ChartBlockProps) {
  const { timezone } = usePageRenderContext();
  const site = useTimezone();
  return <ChartContent {...props} timezone={timezone || site} />;
}

function ChartContent({
  frozen,
  timezone,
  data,
  blockKey,
  compact,
  pickable = false,
  timeSelection,
  scatterSelection,
  onMark,
  highlightedRows: externalRows,
  highlightEntity,
  onHoverEntity,
  viewMode,
  onViewModeChange,
  hideToolbar = false,
}: ChartBlockProps & { timezone?: string }) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel, resolveTimelineEvent } = usePageLabels();
  const { eventLinks, selectedEvent, reading, staticMode, exportMeta } = usePageRenderContext();
  const instance = useId();
  const pick = useChartPick('report:' + (exportMeta?.reportId ?? '') + ':' + (blockKey || instance) + ':' + (exportMeta?.version ?? ''));
  const linkedEvent = selectedEvent && blockKey && eventLinks?.get(selectedEvent)?.chartKeys.includes(blockKey) ? selectedEvent : undefined;
  const events = blockKey && eventLinks ? [...eventLinks].filter(([, link]) => link.chartKeys.includes(blockKey)) : [];
  const timeline = linkedEvent ?? events[0]?.[0];
  const colorMode = useColorMode();
  const palette = usePaletteKey();
  const multipleDays = events.length > 1 && events.some(([event]) => dayKey(event.at, timezone) !== dayKey(events[0][0].at, timezone));
  const pendingEvent = useRef<(() => void) | undefined>(undefined);
  const [localTable, setLocalTable] = useState(false);
  const [hiddenSeries, setHiddenSeries] = useState<Set<string>>(() => new Set());
  const hostRef = useRef<HTMLDivElement | null>(null);
  const boundChartRef = useRef<EChartsType | null>(null);
  const localHoverRef = useRef<string | null>(null);
  const highlightEntityRef = useRef(highlightEntity);
  highlightEntityRef.current = highlightEntity;
  const onHoverEntityRef = useRef(onHoverEntity);
  onHoverEntityRef.current = onHoverEntity;
  const optionRef = useRef<EChartsCoreOption | null>(null);
  const width = useContainerWidth(hostRef);
  const narrow = width > 0 && width < NARROW_CHART_WIDTH;

  const showTable = viewMode ? viewMode === 'table' : localTable;
  const links = useReportLinks(showTable || staticMode || hiddenSeries.size ? undefined : blockKey, pick.items);
  const highlightedRows = useMemo(() => {
    if (externalRows || !blockKey || staticMode) return externalRows;
    const selected = pick.items.flatMap(item => item.slice?.field === 'marks' ? item.slice.rows : []);
    return selected.length ? new Set([...links.rows, ...selected]) : links.rows;
  }, [externalRows, blockKey, staticMode, pick.items, links.rows]);
  const toggleTable = () => {
    if (onViewModeChange) {
      onViewModeChange(showTable ? 'chart' : 'table');
    } else {
      setLocalTable(v => !v);
    }
  };

  const kind = data.kind ?? 'line';
  const isTimeSeries = kind === 'line' || kind === 'area';

  const compileLabels = useMemo<ChartCompileLabels>(
    () => ({
      threshold: t('chart.threshold', { value: '{{value}}' }),
      incidentWindow: t('chart.incidentWindow'),
      recovered: t('table.values.recovered'),
      noData: t('chart.noData'),
      eventsCount: count => t('chart.eventsCount', { count }),
      onlySamples: count => t('chart.onlySamples', { count }),
      allZero: (name, count) =>
        name ? t('chart.allZero', { name, count }) : t('chart.allZeroUnnamed', { count }),
      stableRange: (name, range) =>
        name ? t('chart.stableRange', { name, range }) : t('chart.stableRangeUnnamed', { range }),
      noSamplesInWindow: win => t('chart.noSamplesInWindow', { window: win }),
      other: t('chart.other'),
    }),
    [t],
  );

  const { compiled, lineVisuals, theme } = useMemo(() => {
    const doc = hostRef.current?.ownerDocument ?? (typeof document !== 'undefined' ? document : undefined);
    const isLight = hostRef.current?.closest('.report-theme-light') || colorMode === 'light';
    const mode: ChartMode = isLight ? 'screen-light' : 'screen-dark';
    const rt = reportChartTheme(mode, doc);
    const visuals = isTimeSeries ? resolveLineSeriesVisuals(data, rt, mode) : [];
    const option = compileChartOption(data, rt, {
      mode,
      timezone,
      compact: compact || narrow,
      narrow,
      width,
      resolveSliceLabel,
      hiddenSeries,
      externalLegend: isTimeSeries,
      labels: compileLabels,
      selectedAt: linkedEvent?.at,
    });
    // A pie may be rendered as a stacked bar or a collapsed ranking. Reuse
    // the click mapping so the highlight follows its original source rows.
    const sourceRows = option?.sourceRows;
    const series = option?.option.series;
    if (highlightedRows?.size && sourceRows && Array.isArray(series)) {
      series.forEach((s, i) => {
        if (!Array.isArray(s.data)) return;
        s.data = s.data.map((raw: unknown, j: number) => {
          if (!sourceRows(i, j).some(row => highlightedRows.has(row))) return raw;
          const mark = raw && typeof raw === 'object' ? raw : { value: raw };
          const style = 'itemStyle' in mark && typeof mark.itemStyle === 'object' ? mark.itemStyle : {};
          return { ...mark, itemStyle: { ...style, borderColor: rt.colors.text, borderWidth: 2 } };
        });
      });
    }
    return { compiled: option, lineVisuals: visuals, theme: rt };
  }, [colorMode, palette, compact, compileLabels, data, hiddenSeries, isTimeSeries, narrow, width, resolveSliceLabel, timezone, linkedEvent, highlightedRows]);

  const mergedTimeSelection = useMemo(
    () => (timeSelection && compiled ? { ...timeSelection, categories: compiled.timeCategories } : undefined),
    [timeSelection, compiled],
  );
  const handleMark = useCallback(
    (series: number, index: number, type: string | undefined, shift: boolean) => {
      if (!onMark || !compiled?.sourceRows) return;
      const rows = compiled.sourceRows(series, index, type);
      if (rows?.length) onMark(rows, shift);
    },
    [onMark, compiled],
  );

  const hasCrossHighlight = highlightEntity !== undefined || onHoverEntity !== undefined;
  const rendersEChart = Boolean(compiled && !showTable && (!compiled.degraded || compiled.degraded.shape === 'sparse'));
  optionRef.current = compiled?.option ?? null;

  useEffect(() => {
    if (!hasCrossHighlight || !rendersEChart || typeof document === 'undefined') {
      boundChartRef.current = null;
      return;
    }
    const host = hostRef.current;
    if (!host) return;
    let cancelled = false;
    let observer: MutationObserver | null = null;
    let getInstance: ((dom: HTMLElement) => EChartsType | undefined) | null = null;

    const handleMouseOver = (event: { seriesName?: unknown; name?: unknown; seriesType?: unknown }) => {
      const entity = extractHoveredEntityName(event);
      if (!entity) return;
      localHoverRef.current = entity;
      onHoverEntityRef.current?.(entity);
    };
    const handleMouseOut = () => {
      if (localHoverRef.current !== null) {
        localHoverRef.current = null;
        onHoverEntityRef.current?.(null);
      }
    };

    const detachChart = (chart: EChartsType | null) => {
      if (!chart || chart.isDisposed()) return;
      chart.off('mouseover', handleMouseOver);
      chart.off('mouseout', handleMouseOut);
      chart.off('globalout', handleMouseOut);
    };

    const bind = () => {
      if (cancelled || !getInstance) return;
      const chartEl = host.querySelector<HTMLElement>('[data-chart-status="ready"]');
      const nextChart = chartEl ? getInstance(chartEl) : undefined;
      if (!nextChart || nextChart.isDisposed()) return;
      if (boundChartRef.current !== nextChart) {
        detachChart(boundChartRef.current);
        boundChartRef.current = nextChart;
        nextChart.on('mouseover', handleMouseOver);
        nextChart.on('mouseout', handleMouseOut);
        nextChart.on('globalout', handleMouseOut);
      }
      if (optionRef.current && highlightEntityRef.current && localHoverRef.current !== highlightEntityRef.current) {
        applyChartCrossHighlight(nextChart, optionRef.current, highlightEntityRef.current);
      }
    };

    void import('echarts/core').then(({ getInstanceByDom }) => {
      if (cancelled) return;
      getInstance = getInstanceByDom;
      bind();
      if (typeof MutationObserver === 'function') {
        observer = new MutationObserver(bind);
        observer.observe(host, {
          attributes: true,
          subtree: true,
          attributeFilter: ['data-chart-status', '_echarts_instance_'],
        });
      }
    }).catch(() => {});

    return () => {
      cancelled = true;
      observer?.disconnect();
      detachChart(boundChartRef.current);
      boundChartRef.current = null;
      if (localHoverRef.current !== null) {
        localHoverRef.current = null;
        onHoverEntityRef.current?.(null);
      }
    };
  }, [hasCrossHighlight, rendersEChart]);

  useEffect(() => {
    if (!hasCrossHighlight || !rendersEChart || !compiled) return;
    const chart = boundChartRef.current;
    if (!chart || chart.isDisposed()) return;
    if (highlightEntity && localHoverRef.current === highlightEntity) return;
    applyChartCrossHighlight(chart, compiled.option, highlightEntity);
  }, [hasCrossHighlight, rendersEChart, compiled, highlightEntity]);

  if (!compiled) {
    if (frozen && showTable) return <ChartDataTable data={data} timezone={timezone} />;
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const kindLabel = data.kind ? t(`chart.kinds.${data.kind}`, { defaultValue: data.kind }) : t('chart.kinds.line');
  const ariaLabel = t('chart.ariaSummary', {
    kind: kindLabel,
    summary: compiled.summaryText,
  });

  const toggleSeries = (name: string) => {
    setHiddenSeries(prev => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  const exploreUrl = !frozen && !reading && safeExploreUrl(data.explore_url);

  const showHighlightBar = Boolean(data.highlight?.text) || !hideToolbar;
  const degraded = compiled.degraded;
  // The assistant owns its original selections and message references, including in read-only mode.
  const origin = blockKey && exportMeta?.reportId && exportMeta.version
    ? { id: exportMeta.reportId, version: exportMeta.version, key: blockKey } : undefined;
  const selection = (pickable || origin) && pick.enabled && !staticMode && !showTable && !timeSelection && !scatterSelection && !onMark
    ? reportSelection(data, pick, {
        origin,
        title: () => reportTitle(hostRef.current, kindLabel, exportMeta?.object),
        timezone, resolveSliceLabel, compiled, visuals: lineVisuals, hidden: hiddenSeries,
      })
    : undefined;
  if (selection?.timeSelection && links.ranges.length) selection.timeSelection.linkedRanges = links.ranges;
  const summaryWindow = degraded?.window;
  const Summary = selection?.timeSelection && summaryWindow ? 'button' : 'div';
  const summaryProps = Summary === 'button' && summaryWindow ? {
    type: 'button' as const,
    onClick: (e: React.MouseEvent) => selection?.timeSelection?.onSelect(summaryWindow[0], summaryWindow[1], e.shiftKey),
  } : undefined;
  const filterable = frozen && lineVisuals.length > 1 && (!degraded || degraded.shape === 'sparse');
  const showInteractiveLegend = filterable || (!showTable && isTimeSeries && lineVisuals.length > 0 && !compiled.usesEndLabel && !degraded);
  // Filtering keeps the compiler's disambiguated names and the original snapshot intact.
  const tableData = filterable && showTable ? {
    ...data,
    series: data.series?.flatMap((series, index) => {
      const label = lineVisuals[index].name;
      return hiddenSeries.has(label) ? [] : [{ ...series, label }];
    }),
  } : data;

  return (
    <div ref={hostRef} className="flex flex-col gap-2" onContextMenu={e => {
      if (!selection || !e.altKey || e.defaultPrevented || !pick.items.length) return;
      e.preventDefault();
      pick.clear();
    }}>
      {timeline && blockKey && (
        <div data-export-hide="" className="flex flex-wrap items-center gap-x-3 text-xs print:hidden">
          <button
            type="button"
            data-timeline-at={timeline.at}
            onClick={() => eventLinks?.get(timeline)?.showEvent(blockKey)}
            className="inline-flex min-h-7 min-w-0 flex-1 items-center gap-1.5 text-left text-accent-fg hover:underline focus-visible:outline-accent-fg"
          >
            <History size={13} className="shrink-0" aria-hidden />
            <span className="shrink-0">{t('blocks.goToTimeline')}</span>
            <time className="shrink-0 tabular-nums" dateTime={new Date(timeline.at).toISOString()} title={formatClock(timeline.at, timezone, true)}>
              {formatClock(timeline.at, timezone)}
            </time>
            <span className="truncate text-muted">{resolveTimelineEvent(timeline)}</span>
          </button>
          {events.length > 1 && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button type="button" data-event-picker="" className="min-h-7 text-accent-fg hover:underline focus-visible:outline-accent-fg">
                  {t('chart.eventsCount', { count: events.length })}
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent
                className="max-h-[min(24rem,var(--radix-dropdown-menu-content-available-height))] w-80"
                onCloseAutoFocus={event => {
                  if (!pendingEvent.current) return;
                  event.preventDefault();
                  pendingEvent.current();
                  pendingEvent.current = undefined;
                }}
              >
                {events.map(([event, link]) => (
                  <DropdownMenuItem key={link.id} onSelect={() => { pendingEvent.current = () => link.showEvent(blockKey); }}
                    className="items-baseline! py-2 text-xs whitespace-normal">
                    <time className="shrink-0 tabular-nums text-muted" dateTime={new Date(event.at).toISOString()}>
                      {formatClock(event.at, timezone, multipleDays)}
                    </time>
                    <span className="line-clamp-2 min-w-0 [overflow-wrap:anywhere]">{resolveTimelineEvent(event)}</span>
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      )}
      {showHighlightBar && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
          <span className="min-w-0 truncate">{data.highlight?.text || ''}</span>
          {!hideToolbar && (
            <span className="inline-flex items-center gap-1 print:hidden" data-export-hide="">
              {exploreUrl && (
                <Tooltip content={t('chart.openInGrafana')}>
                  <a
                    href={exploreUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    aria-label={t('chart.openInGrafana')}
                    className="motion-fast inline-flex size-6 items-center justify-center rounded-md text-dim transition-colors hover:bg-accent-soft hover:text-accent-text focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-fg"
                  >
                    <ExternalLink size={13} aria-hidden />
                  </a>
                </Tooltip>
              )}
              <IconButton
                label={showTable ? t('chart.showChart') : t('chart.showTable')}
                aria-pressed={showTable}
                onClick={toggleTable}
              >
                {showTable ? <BarChart3 size={13} /> : <TableIcon size={13} />}
              </IconButton>
            </span>
          )}
        </div>
      )}

      {showTable ? (
        <ChartDataTable data={tableData} timezone={timezone} />
      ) : degraded?.shape === 'empty' ? (
        <div className="flex min-h-[48px] items-center text-xs text-dim">
          <span>{degraded.headline}</span>
        </div>
      ) : degraded?.shape === 'zero' ? (
        <Summary {...summaryProps} className="flex min-h-[48px] items-center gap-2 text-left text-[13px] tabular-nums text-muted">
          <span
            aria-hidden
            className="size-2 shrink-0 rounded-full"
            style={{ backgroundColor: degraded.color ?? theme.colors.categorical[0] }}
          />
          <span>{degraded.headline}</span>
        </Summary>
      ) : degraded?.shape === 'flat' ? (
        <Summary {...summaryProps} className="flex min-h-[48px] flex-wrap items-center gap-3 text-left">
          <span className="text-[13px] font-medium tabular-nums text-fg">{degraded.headline}</span>
          <FlatMiniSparkline degraded={degraded} fallbackColor={theme.colors.categorical[0]} />
        </Summary>
      ) : (
        <EChart
          scatterSelection={scatterSelection}
          timeSelection={mergedTimeSelection}
          onMark={onMark && compiled.sourceRows ? handleMark : undefined}
          {...selection}
          option={compiled.option}
          height={compiled.height}
          ariaLabel={ariaLabel}
        />
      )}
      {(compiled.samplingNotice || degraded?.shape === 'sparse') && (
        <p className="m-0 text-xs text-muted">
          {[degraded?.shape === 'sparse' && degraded.headline,
            compiled.samplingNotice && t(`chart.coverage.${compiled.samplingNotice}`)].filter(Boolean).join(' · ')}
        </p>
      )}
      {showInteractiveLegend && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line pt-1.5 text-xs">
          {lineVisuals.map(vis => {
            const isHidden = hiddenSeries.has(vis.name);
            const unitTag = data.axis_units ? formatUnitLabel(vis.unit) : '';
            const crossHighlighted = matchesCrossHighlightEntity(highlightEntity, vis.name);
            return (
              <button
                key={vis.name}
                type="button"
                aria-pressed={!isHidden}
                data-cross-highlighted={crossHighlighted || undefined}
                disabled={filterable && !isHidden && hiddenSeries.size === lineVisuals.length - 1}
                onClick={() => toggleSeries(vis.name)}
                onMouseEnter={onHoverEntity ? () => onHoverEntity(vis.name) : undefined}
                onMouseLeave={onHoverEntity ? () => onHoverEntity(null) : undefined}
                className={cx(
                  'motion-fast inline-flex min-h-7 max-w-full cursor-pointer items-center gap-1.5 rounded px-1.5 text-left transition-colors hover:bg-panel-2 data-[cross-highlighted=true]:bg-info-soft/50 pointer-coarse:min-h-9',
                  isHidden && 'text-dim',
                )}
              >
                <span
                  aria-hidden
                  className="inline-block h-0.5 w-3 shrink-0 rounded-full"
                  style={{
                    backgroundColor: vis.dash === 'solid' ? vis.color : 'transparent',
                    borderTop: vis.dash !== 'solid' ? `2px ${vis.dash} ${vis.color}` : undefined,
                  }}
                />
                <span className={cx('truncate', isHidden ? 'line-through' : 'text-muted')}>
                  {vis.name}
                </span>
                {vis.lastValue !== null && (
                  <span className={cx('shrink-0 font-semibold tabular-nums', !isHidden && 'text-fg')}>
                    {formatMetricValue(vis.lastValue, vis.unit)}
                  </span>
                )}
                {unitTag && vis.lastValue === null && (
                  <span className="shrink-0 text-xs text-muted">{unitTag}</span>
                )}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
