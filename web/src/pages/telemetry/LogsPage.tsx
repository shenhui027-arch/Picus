import { Fragment, startTransition, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useNavigate, useNavigationType } from 'react-router';
import { ExploreLink, useExploreParams } from './exploreNavigation';
import { ChevronDown, ChevronRight, GitBranch, MinusCircle, PanelLeftClose, PanelLeftOpen, Undo2 } from 'lucide-react';
import { keepPreviousData, useQueries, useQuery, type UseQueryResult } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, buttonClass, Drawer, EmptyState, HierarchyTreemapChart, HorizontalBarChart, IconButton, Input, PinnedPage, Segmented, StaleStrip, StatusPill, Tooltip, TrendComboChart, type HierarchyNode, type TrendSeries } from '../../ui';
import { errorMessage, fixedRange, GrafanaLink, isErrorLevel, isWarnLevel, logLevelTone, Pager, useCursorPages, parseRangeSeconds, Skeleton, SourceErrorState, TimeRangePicker, formatTime, rangeToIso, useTelemetryConfig, useTimeRange, type TimeRange } from './common';
import { ExploreHeader, exploreTabParams } from './ExploreTabs';
import { TraceDetailPanel } from './TraceDetail';
import { defaultLogQuery, exploreLogQuery, logIdentityLabels, logServiceScope, logServiceSelector } from './links';
import { toLogBuckets } from './logBuckets';
import { fetchFacets, fetchLogLabelValues, fetchLogs, fetchLogStats, fetchVolume, logLimit, logPageSizes, type LogLine, type LogQueryResult } from './logsApi';
import { excludedValues, facetValue, toggleExclude, toggleFacet, withoutFacet } from './logqlFacets';

const previewChars = 600;

/** An absolute window from `?from=&to=` (Unix seconds); anything but two integers with from < to is ignored. */
/**
 * How many in-page query steps lie behind this history entry. Each new query or time range pushes an entry carrying
 * `{ logsDepth: depth + 1 }`; arriving from the nav or another page carries none, so that entry is depth 0.
 */
function historyDepth(state: unknown): number {
  if (typeof state !== 'object' || state === null || !('logsDepth' in state)) return 0;
  const depth = state.logsDepth;
  return typeof depth === 'number' && Number.isInteger(depth) && depth >= 0 ? depth : 0;
}

/** The level filter the legend sets: Loki's detected_level, the label the facets count as well. */
const levelFacet = 'detected_level';

function VolumeSection({ query, range, runSeq, pickedLevel, onPickLevel, onZoomRange, shown }: {
  query: string;
  range: TimeRange;
  runSeq: number;
  pickedLevel?: string;
  onPickLevel: (level: string) => void;
  onZoomRange: (window: TimeRange) => void;
  /** Which lines the page below holds, 1-based, when the window holds more than one page. */
  shown?: { from: number; to: number };
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [stackMode, setStackMode] = useState<'stacked' | 'percent'>('stacked');
  const volume = useQuery({
    queryKey: ['telemetry', 'logs', 'volume', query, range.start, range.end, runSeq],
    queryFn: () => fetchVolume(query, range),
    staleTime: 30_000,
    retry: false,
  });
  const buckets = useMemo(() => (volume.data ? toLogBuckets(volume.data, range) : []), [volume.data, range.start, range.end]);
  const stepMs = (volume.data?.step ?? 0) * 1000;
  const totals = useMemo(
    () => buckets.reduce((sum, b) => ({ error: sum.error + b.error, warn: sum.warn + b.warn, other: sum.other + b.other }), { error: 0, warn: 0, other: 0 }),
    [buckets],
  );
  const dates = useMemo(() => {
    const mode = range.end - range.start >= 86400 ? 'date' : 'minute';
    return buckets.map(b => formatTime(b.time, timeZone, mode));
  }, [buckets, range.start, range.end, timeZone]);
  const series = useMemo<TrendSeries[]>(() => [
    { name: t('logs.volume.levels.error'), data: buckets.map(b => b.error), type: 'bar', stack: 'volume', tone: 'bad', barMaxWidth: 24 },
    { name: t('logs.volume.levels.warn'), data: buckets.map(b => b.warn), type: 'bar', stack: 'volume', tone: 'warn', barMaxWidth: 24 },
    { name: t('logs.volume.levels.other'), data: buckets.map(b => b.other), type: 'bar', stack: 'volume', tone: 'accent', barMaxWidth: 24 },
  ], [buckets, t]);

  // Nothing counted in this window (or the store keeps no volume for it): no empty chart, and no "0" over a list
  // that may still hold lines.
  if (volume.isSuccess && volume.data.count === 0) return null;

  const legend = [
    { key: 'error', value: 'error', swatch: 'bg-bad', count: totals.error },
    { key: 'warn', value: 'warn', swatch: 'bg-warn', count: totals.warn },
    { key: 'other', value: '', swatch: 'bg-bar', count: totals.other },
  ] as const;

  return (
    <section aria-label={t('logs.volume.label')} className="shrink-0 border-b border-panel-2 px-4 pb-2.5 pt-3 md:pl-5 md:pr-7">
      {volume.isError ? (
        <div role="alert" className="flex flex-wrap items-center gap-2 text-[13px] text-bad">
          <span>{t('logs.volume.failed')}: {errorMessage(volume.error)}</span>
          <Button size="sm" variant="ghost" onClick={() => void volume.refetch()}>{t('common.retry')}</Button>
        </div>
      ) : (
        <>
          <div className="mb-1.5 flex min-h-6 flex-wrap items-center gap-3 text-[13px]">
            <span className="tabular-nums">
              {!volume.data ? '—' : shown ? (
                <>
                  <b className="font-semibold">{t('logs.volume.window', { from: shown.from, to: shown.to })}</b>
                  <span className="text-muted"> · {t('logs.volume.about', { count: volume.data.count })}</span>
                </>
              ) : (
                <b className="font-semibold">{t('logs.volume.count', { count: volume.data.count })}</b>
              )}
            </span>
            {volume.data && (
              <span className="ui-reveal ml-auto flex flex-wrap items-center gap-2 text-xs">
                <span className="flex flex-wrap items-center gap-1">
                  {legend.map(item => {
                    const label = t(`logs.volume.levels.${item.key}`);
                    const body = (
                      <>
                        <span aria-hidden className={`size-2 rounded-sm ${item.swatch}`} />
                        <span>{label}</span>
                        <span className="tabular-nums text-dim">{formatNumber(item.count)}</span>
                      </>
                    );
                    if (!item.value || item.count === 0) {
                      return <span key={item.key} className="inline-flex items-center gap-1.5 px-1.5 py-0.5 text-muted">{body}</span>;
                    }
                    const active = pickedLevel === item.value;
                    return (
                      <Tooltip key={item.key} content={active ? t('logs.facets.unpick') : t('logs.volume.onlyLevel', { level: label })}>
                        <button
                          type="button"
                          aria-pressed={active}
                          onClick={() => onPickLevel(item.value)}
                          className={`motion-fast inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 transition-colors ${active ? 'bg-selected text-fg' : 'text-muted hover:bg-panel-2 hover:text-fg'}`}
                        >
                          {body}
                        </button>
                      </Tooltip>
                    );
                  })}
                </span>
                <Segmented<'stacked' | 'percent'>
                  size="xs"
                  label={t('logs.volume.chart')}
                  value={stackMode}
                  onChange={setStackMode}
                  options={[
                    { value: 'stacked', label: t('logs.volume.stackAbsolute') },
                    { value: 'percent', label: t('logs.volume.stackPercent') },
                  ]}
                />
              </span>
            )}
          </div>
          {volume.data ? (
            <TrendComboChart
              sourceKey="logs-volume"
              ariaLabel={t('logs.volume.chart')}
              dates={dates}
              series={series}
              stackMode={stackMode}
              yAxis={stackMode === 'percent' ? [{ max: 100, formatLabel: v => `${v}%` }] : undefined}
              legend={false}
              height={128}
              enableBrush
              rangeActionLabel={t('logs.volume.zoomRange')}
              onRangeSelect={(fromLabel, toLabel) => {
                const lo = dates.indexOf(fromLabel);
                const hi = dates.lastIndexOf(toLabel);
                if (lo < 0 || hi < lo || !stepMs) return;
                const start = Math.floor((buckets[lo].time - stepMs) / 1000);
                const end = Math.ceil(buckets[hi].time / 1000);
                if (end > start) onZoomRange({ start, end });
              }}
            />
          ) : (
            <div className="h-[128px]"><Skeleton height={128} /></div>
          )}
        </>
      )}
    </section>
  );
}

function TopServicesStatsSection({ query, serviceLabel, range, runSeq, onPickService }: {
  query: string;
  serviceLabel: string;
  range: TimeRange;
  runSeq: number;
  onPickService: (label: string, service: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);
  const stats = useQuery({
    queryKey: ['telemetry', 'logs', 'stats', query, range.start, range.end, runSeq],
    queryFn: () => fetchLogStats(query, range),
    enabled: open,
    staleTime: 30_000,
    retry: false,
  });

  if (stats.isError && stats.error instanceof ApiError && stats.error.status === 404) {
    return null;
  }

  const services = stats.data?.services ?? [];
  const stackedSeries = [
    { name: t('logs.volume.levels.error'), tone: 'bad' as const },
    { name: t('logs.volume.levels.warn'), tone: 'warn' as const },
    { name: t('logs.volume.levels.other'), tone: 'accent' as const },
  ];
  const barItems = services.slice(0, 10).map(entry => {
    let error = 0;
    let warn = 0;
    let other = 0;
    for (const [level, count] of Object.entries(entry.levels ?? {})) {
      if (isErrorLevel(level)) error += count;
      else if (isWarnLevel(level)) warn += count;
      else other += count;
    }
    return {
      key: entry.service,
      label: entry.service,
      values: [error, warn, other],
      detail: `${t('logs.volume.levels.error')} ${error} · ${t('logs.volume.levels.warn')} ${warn} · ${t('logs.volume.levels.other')} ${other}`,
    };
  });
  const targetLabel = stats.data?.service_label || serviceLabel;
  const errorTreemapNodes: HierarchyNode[] = useMemo(() => {
    const rows: HierarchyNode[] = [];
    for (const entry of services) {
      let error = 0;
      let warn = 0;
      for (const [level, count] of Object.entries(entry.levels ?? {})) {
        if (isErrorLevel(level)) error += count;
        else if (isWarnLevel(level)) warn += count;
      }
      if (error > 0) {
        rows.push({
          key: entry.service,
          name: entry.service,
          value: error,
          tone: 'bad',
          detail: `${t('logs.volume.levels.error')} ${error}${warn > 0 ? ` · ${t('logs.volume.levels.warn')} ${warn}` : ''}`,
        });
      }
    }
    return rows;
  }, [services, t]);

  return (
    <section aria-label={t('logs.volume.topServices')} className="shrink-0 border-b border-panel-2 px-4 py-2 md:pl-5 md:pr-7">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        className="motion-fast flex items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-fg"
      >
        {open ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
        <span>{t('logs.volume.topServices')}</span>
        <span className="hidden text-[11px] font-normal text-dim sm:inline">{t('logs.volume.topServicesHint')}</span>
      </button>
      {open && (
        <div className="mt-2">
          {stats.isPending ? (
            <Skeleton height={140} />
          ) : stats.isError ? (
            <p className="text-xs text-muted">{t('logs.volume.topServicesEmpty')}</p>
          ) : barItems.length === 0 ? (
            <p className="text-xs text-muted">{t('logs.volume.topServicesEmpty')}</p>
          ) : (
            <div className={errorTreemapNodes.length > 0 ? 'grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]' : undefined}>
              <HorizontalBarChart
                sourceKey="logs-top-services"
                ariaLabel={t('logs.volume.topServices')}
                items={barItems}
                stackedSeries={stackedSeries}
                height={Math.max(150, Math.min(280, barItems.length * 26 + 44))}
                onItemClick={service => onPickService(targetLabel, service)}
              />
              {errorTreemapNodes.length > 0 && (
                <HierarchyTreemapChart
                  sourceKey="logs-error-services-treemap"
                  title={t('logs.volume.serviceTreemap')}
                  ariaLabel={t('logs.volume.serviceTreemap')}
                  nodes={errorTreemapNodes}
                  unit={t('logs.volume.errorCount')}
                  height={Math.max(150, Math.min(280, barItems.length * 26 + 44))}
                  onNodeClick={service => onPickService(targetLabel, service)}
                />
              )}
            </div>
          )}
        </div>
      )}
    </section>
  );
}

const facetsFoldedKey = 'picus.logs.facets.folded';
function readFacetsFolded(): boolean {
  try {
    return localStorage.getItem(facetsFoldedKey) === '1';
  } catch {
    return false;
  }
}

function FacetsAside({ query, serviceLabel, range, runSeq, onPick, onExclude }: { query: string; serviceLabel: string; range: TimeRange; runSeq: number; onPick: (label: string, value: string) => void; onExclude: (label: string, value: string) => void }) {
  const { t } = useTranslation('telemetry');
  const facets = useQuery({
    queryKey: ['telemetry', 'logs', 'facets', query, range.start, range.end, runSeq],
    queryFn: () => fetchFacets(query, range),
    staleTime: 30_000,
    retry: false,
  });
  const groups = (facets.data?.items ?? []).filter(group => group.values.length > 0);
  // A label with a picked value lists its values as if it were not picked (the other filters still apply), so another
  // value can replace it in one click. Same query key shape as above, so going back to that query reuses the result.
  const pickedGroups = groups.filter(g => facetValue(query, g.label, serviceLabel) !== undefined);
  const unpicked = useQueries({
    queries: pickedGroups.map(group => {
      const other = withoutFacet(query, group.label, serviceLabel);
      return {
        queryKey: ['telemetry', 'logs', 'facets', other, range.start, range.end, runSeq],
        queryFn: () => fetchFacets(other, range),
        staleTime: 30_000,
        retry: false,
      };
    }),
  });

  const [folded, setFolded] = useState(readFacetsFolded);
  const fold = (next: boolean) => {
    setFolded(next);
    try {
      localStorage.setItem(facetsFoldedKey, next ? '1' : '0');
    } catch {
      // Private windows may refuse storage; the fold then lasts for this visit.
    }
  };
  // Nothing to count in this window: the column folds away rather than hold a sentence.
  const empty = facets.isSuccess && groups.length === 0;

  if (folded || empty) {
    return (
      <aside aria-label={t('logs.facets.label')} className="hidden shrink-0 flex-col items-center border-r border-panel-2 py-3 pl-3 pr-1 md:flex">
        <Tooltip content={empty ? t('logs.facets.empty') : t('logs.facets.expand')}>
          <span>
            <IconButton label={t('logs.facets.expand')} disabled={empty} onClick={() => fold(false)}>
              <PanelLeftOpen size={15} aria-hidden />
            </IconButton>
          </span>
        </Tooltip>
      </aside>
    );
  }

  return (
    <aside aria-label={t('logs.facets.label')} className="ui-scroll ui-reveal flex max-h-[30vh] shrink-0 flex-col gap-3.5 overflow-y-auto border-b border-panel-2 px-4 py-3 text-[13px] md:max-h-none md:w-56 md:border-b-0 md:border-r md:pl-7 md:pr-3">
      <div className="-mb-1 hidden items-center justify-between md:flex">
        <span className="text-xs font-medium text-muted">{t('logs.facets.title')}</span>
        <IconButton label={t('logs.facets.collapse')} onClick={() => fold(true)} className="!size-6">
          <PanelLeftClose size={14} aria-hidden />
        </IconButton>
      </div>
      {facets.isError ? (
        <div role="alert" className="flex flex-col items-start gap-1.5 text-xs leading-5 text-bad">
          <p>{t('logs.facets.failed')}: {errorMessage(facets.error)}</p>
          <Button size="sm" variant="ghost" onClick={() => void facets.refetch()}>{t('common.retry')}</Button>
        </div>
      ) : facets.isPending ? (
        <div className="flex flex-col gap-2"><Skeleton height={14} /><Skeleton height={14} /><Skeleton height={14} /></div>
      ) : (
        groups.map(group => {
          const picked = facetValue(query, group.label, serviceLabel);
          const excluded = excludedValues(query, group.label);
          const title = t(`logs.facets.fields.${group.label === serviceLabel ? 'service_name' : group.label}`, { defaultValue: group.title });
          const i = pickedGroups.indexOf(group);
          const values = unpicked[i]?.data?.items.find(g => g.label === group.label)?.values ?? group.values;
          return (
            <div key={group.label} className="flex flex-col gap-1">
              <h2 className="text-xs font-semibold leading-[18px] text-dim">{title}</h2>
              {values.map(item => {
                const active = item.value === picked;
                return (
                  <div key={item.value} className={`group -mx-1.5 flex min-h-[26px] items-center rounded motion-fast transition-colors ${active ? 'bg-selected text-fg' : 'hover:bg-panel'}`}>
                    <Tooltip content={active ? t('logs.facets.unpick') : t('logs.facets.pick', { field: title, value: item.value })}>
                      <button
                        type="button"
                        aria-pressed={active}
                        onClick={() => onPick(group.label, item.value)}
                        className="flex min-h-[26px] min-w-0 flex-1 items-center gap-2 pl-1.5 text-left"
                      >
                        <span className="min-w-0 flex-1 truncate font-mono text-xs">{item.value}</span>
                        <span className="tabular-nums text-dim">{formatNumber(item.count)}</span>
                      </button>
                    </Tooltip>
                    <IconButton
                      label={t('logs.facets.exclude', { field: title, value: item.value })}
                      onClick={() => onExclude(group.label, item.value)}
                      className="!size-6 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
                    >
                      <MinusCircle size={13} aria-hidden />
                    </IconButton>
                  </div>
                );
              })}
              {excluded.map(value => (
                <Tooltip key={`not-${value}`} content={t('logs.facets.unexclude')}>
                  <button
                    type="button"
                    aria-pressed
                    onClick={() => onExclude(group.label, value)}
                    className="ui-reveal -mx-1.5 flex min-h-[26px] items-center gap-2 rounded px-1.5 text-left text-dim motion-fast transition-colors hover:bg-panel hover:text-fg"
                  >
                    <MinusCircle size={12} aria-hidden className="shrink-0 text-bad-text" />
                    <span className="min-w-0 flex-1 truncate font-mono text-xs line-through">{value}</span>
                  </button>
                </Tooltip>
              ))}
            </div>
          );
        })
      )}
    </aside>
  );
}

function LogRow({
  line,
  expanded,
  onToggle,
  onOpenTrace,
  timeZone,
  traceSearch,
}: {
  line: LogLine;
  expanded: boolean;
  onToggle: () => void;
  onOpenTrace: (traceId: string) => void;
  timeZone: string | undefined;
  traceSearch: string;
}) {
  const { t } = useTranslation('telemetry');
  const traceId = line.trace_id || line.labels.trace_id;

  return (
    <>
      <tr
        tabIndex={0}
        aria-expanded={expanded}
        data-quiet-focus
        onClick={() => {
          if (window.getSelection()?.toString()) return;
          onToggle();
        }}
        onKeyDown={event => {
          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
            event.preventDefault();
            onToggle();
          }
        }}
        className={`cursor-pointer border-t border-panel-2 align-top motion-fast transition-colors hover:bg-panel-2/40 focus-visible:bg-panel-2/60 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)] ${expanded ? 'bg-selected' : ''}`}
      >
        <td className="w-px whitespace-nowrap py-1.5 pl-4 pr-2 text-muted md:pl-5">
          <Tooltip content={formatTime(line.time, timeZone, 'date')}><span>{formatTime(line.time, timeZone, 'millis')}</span></Tooltip>
        </td>
        <td className="w-px whitespace-nowrap px-2 py-1.5">
          {line.level && line.level.toLowerCase() !== 'unknown'
            ? <StatusPill tone={logLevelTone(line.level)}>{line.level}</StatusPill>
            : <span className="font-mono text-xs text-dim">—</span>}
        </td>
        <td className="w-px whitespace-nowrap px-2 py-1.5 text-muted">
          {line.service || '—'}
          {line.labels.deployment_environment === 'demo' && <span className="ml-1.5"><StatusPill tone="info">{t('common.demo')}</StatusPill></span>}
        </td>
        <td className="py-1.5 pl-2 pr-4 [overflow-wrap:anywhere] md:pr-7">
          <div className="flex items-start justify-between gap-2">
            {expanded ? (
              <span className="min-w-0 flex-1 whitespace-pre-wrap">{line.line}</span>
            ) : (
              <span className="min-w-0 flex-1 line-clamp-3">{line.line.length > previewChars ? `${line.line.slice(0, previewChars)}…` : line.line}</span>
            )}
            {traceId && (
              <Tooltip content={traceId}>
                <button
                  type="button"
                  onClick={e => {
                    e.stopPropagation();
                    onOpenTrace(traceId);
                  }}
                  className="inline-flex shrink-0 items-center gap-1 rounded border border-accent/40 bg-accent-soft px-1.5 py-0.5 font-mono text-[11px] text-accent-text hover:brightness-110"
                >
                  <GitBranch size={11} aria-hidden />
                  {traceId.slice(0, 8)}
                </button>
              </Tooltip>
            )}
          </div>
        </td>
      </tr>
      {expanded && (
        <tr className="bg-selected align-top">
          <td colSpan={4} className="py-2 pl-4 pr-4 md:pl-5 md:pr-7">
            <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 text-[11px] leading-4">
              {Object.entries(line.labels).map(([key, value]) => (
                <Fragment key={key}>
                  <dt className="text-dim">{key}</dt>
                  <dd className="[overflow-wrap:anywhere]">{value}</dd>
                </Fragment>
              ))}
            </dl>
            {traceId && (
              <ExploreLink to={`/explore?${traceSearch}&trace=${encodeURIComponent(traceId)}`} className="mt-2 inline-block font-sans text-[13px] text-accent-fg hover:underline">
                {t('logs.table.viewTrace')}
              </ExploreLink>
            )}
          </td>
        </tr>
      )}
    </>
  );
}

function LogTable({ logs, traceSearch, onReset }: { logs: UseQueryResult<LogQueryResult>; traceSearch: string; onReset?: () => void }) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [expanded, setExpanded] = useState<string | null>(null);
  const [drawerTraceId, setDrawerTraceId] = useState<string | null>(null);

  const sectionRef = useRef<HTMLElement>(null);
  // A new result set (another page, say) invalidates the row identities: close whatever was open and start at its top.
  useEffect(() => {
    setExpanded(null);
    sectionRef.current?.scrollTo({ top: 0 });
  }, [logs.data]);

  let body;
  if (logs.isError && !logs.data) {
    body = <SourceErrorState error={logs.error} onRetry={() => void logs.refetch()} />;
  } else if (!logs.data) {
    body = <div className="px-4 py-4 md:px-5"><Skeleton height={160} /></div>;
  } else if (logs.data.items.length === 0) {
    body = <EmptyState title={t('logs.table.empty')} action={onReset && <Button size="sm" onClick={onReset}>{t('logs.table.resetQuery')}</Button>} />;
  } else {
    const items = logs.data.items;
    body = (
      <>
        <table className="w-full min-w-[760px] border-collapse font-mono text-xs leading-5">
          <thead className="sticky top-0 z-[1] bg-bg shadow-[inset_0_-1px_0_var(--color-panel-2)]">
            <tr className="text-left font-sans text-dim">
              <th className="w-px whitespace-nowrap py-2 pl-4 pr-2 font-medium md:pl-5">{t('logs.table.time')}</th>
              <th className="w-px whitespace-nowrap p-2 font-medium">{t('logs.table.level')}</th>
              <th className="w-px whitespace-nowrap p-2 font-medium">{t('logs.table.service')}</th>
              <th className="py-2 pl-2 pr-4 font-medium md:pr-7">{t('logs.table.message')}</th>
            </tr>
          </thead>
          <tbody>
            {items.map((line, i) => {
              const id = `${i}-${line.time}`;
              return (
                <LogRow
                  key={id}
                  line={line}
                  timeZone={timeZone}
                  traceSearch={traceSearch}
                  expanded={expanded === id}
                  onToggle={() => setExpanded(expanded === id ? null : id)}
                  onOpenTrace={setDrawerTraceId}
                />
              );
            })}
          </tbody>
        </table>
        <p className="px-4 py-1.5 text-xs text-dim md:px-5">{t('logs.table.shown', { count: items.length })}</p>
      </>
    );
  }
  return (
    <section
      ref={sectionRef}
      aria-label={t('logs.table.label')}
      className={`motion-base min-h-[260px] shrink-0 overflow-x-auto transition-opacity md:min-h-[260px] md:flex-1 md:shrink md:overflow-auto ${logs.isPlaceholderData ? 'opacity-60' : ''}`}
    >
      {logs.isError && logs.data && <StaleStrip onRetry={() => void logs.refetch()} />}
      {body}
      <Drawer
        open={drawerTraceId !== null}
        onClose={() => setDrawerTraceId(null)}
        title={<span className="font-mono text-sm">{drawerTraceId}</span>}
        width="w-[min(920px,100vw)]"
        actions={
          drawerTraceId && (
            <ExploreLink
              to={`/explore?${traceSearch}&trace=${encodeURIComponent(drawerTraceId)}`}
              className={buttonClass({ size: 'sm' })}
            >
              {t('logs.table.viewTrace')}
            </ExploreLink>
          )
        }
      >
        {drawerTraceId && (
          <div className="p-4">
            <TraceDetailPanel traceId={drawerTraceId} />
          </div>
        )}
      </Drawer>
    </section>
  );
}

export function LogsPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useExploreParams();
  const location = useLocation();
  const navigate = useNavigate();
  const navigationType = useNavigationType();
  const depth = historyDepth(location.state);
  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? 'service_name';
  const defaultQuery = defaultLogQuery(serviceLabel);
  const fromParam = params.get('from');
  const toParam = params.get('to');
  const fixed = useMemo(() => fixedRange(fromParam, toParam), [fromParam, toParam]);
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);
  const service = params.has('q') ? '' : params.get('service') ?? '';
  const requestedNamespace = service ? params.get('namespace') ?? '' : '';
  const requestedEnvironment = service ? params.get('environment') ?? '' : '';
  // Probed within this service's streams, so a label other services carry does not count as this one's scope.
  const serviceSelector = logServiceSelector(serviceLabel, service);
  const identity = useQueries({
    queries: logIdentityLabels.map(label => ({
      queryKey: ['telemetry', 'log-label', label, serviceSelector, range.start, range.end],
      queryFn: () => fetchLogLabelValues(label, range, serviceSelector),
      enabled: !config.isPending && (label === 'service_namespace' ? !!requestedNamespace : !!requestedEnvironment),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const scope = logServiceScope(params, Object.fromEntries(logIdentityLabels.map((label, index) => [label, identity[index]?.data])));
  const queryReady = params.has('q') || (!config.isPending && !identity.some(query => query.isLoading));
  const partialScope = queryReady && (requestedNamespace !== scope.namespace || requestedEnvironment !== scope.environment) && !!service;
  const applied = exploreLogQuery(params, serviceLabel, scope);
  const [draft, setDraft] = useState(applied);
  const [runSeq, setRunSeq] = useState(0);
  const subjectRange = useMemo(() => rangeToIso(range), [range]);
  usePageSubject(applied.trim() ? { kind: 'log_query', id: applied, name: applied, range: subjectRange } : null);

  // Arriving from another page with `?q=` (or going back) replaces whatever was being typed.
  useEffect(() => setDraft(applied), [applied]);

  // Going back (this page's button or the browser's) lands on an earlier query: run it again rather than show a stale result.
  // Adjusted while rendering, not in an effect, so the stale range is never fetched first.
  const [seenKey, setSeenKey] = useState(location.key);
  if (location.key !== seenKey) {
    setSeenKey(location.key);
    if (navigationType === 'POP') {
      refresh();
      setRunSeq(n => n + 1);
    }
  }

  // Running a query keeps an absolute window (that is what the user arrived with); otherwise it re-anchors the preset to now.
  // A new query is a step the back button can undo; re-running the same one replaces the entry and keeps its depth.
  const run = (input: string) => {
    const query = input.trim();
    // The router applies the new URL in a transition; re-anchoring in the same one keeps the old query from being fetched again.
    startTransition(() => {
      const next = new URLSearchParams(params);
      if (query !== applied || next.has('q')) next.set('q', query);
      if (fixed) {
        next.set('from', String(fixed.start));
        next.set('to', String(fixed.end));
        next.delete('range');
      } else {
        next.set('range', String(seconds));
        next.delete('from');
        next.delete('to');
      }
      setParams(
        next,
        query === applied ? { replace: true, state: location.state } : { state: { logsDepth: depth + 1 } },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  // Picking any preset leaves the absolute window: drop from/to and remember the preset instead. It is a step too.
  const changeRange = (value: number) => {
    startTransition(() => {
      setSeconds(value);
      const next = new URLSearchParams(params);
      next.set('range', String(value));
      next.delete('from');
      next.delete('to');
      setParams(next, { state: { logsDepth: depth + 1 } });
    });
  };

  // An absolute window is a step too; it replaces any preset.
  const changeFixed = (window: TimeRange) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('from', String(window.start));
      next.set('to', String(window.end));
      next.delete('range');
      setParams(next, { state: { logsDepth: depth + 1 } });
    });
  };

  // A facet click picks a value, swaps it for another of the same label, or clears it when picked again.
  const pick = (label: string, value: string) => run(toggleFacet(applied, label, value, serviceLabel));
  // Excluding a value adds `| label!="value"`; excluding it again takes that back.
  const exclude = (label: string, value: string) => run(toggleExclude(applied, label, value, serviceLabel));

  const [pageSize, setPageSize] = useState(logLimit);
  // A new query, window or page size starts from the newest lines again.
  const pages = useCursorPages(JSON.stringify([applied, range.start, range.end, runSeq, pageSize]));
  const logs = useQuery({
    queryKey: ['telemetry', 'logs', 'query', applied, range.start, range.end, runSeq, pageSize, pages.cursor],
    queryFn: () => fetchLogs(applied, range, { cursor: pages.cursor, limit: pageSize }),
    enabled: queryReady,
    // Turning a page keeps the current one on screen, dimmed, until the next arrives.
    placeholderData: pages.page > 0 || pages.cursor ? keepPreviousData : undefined,
    staleTime: 30_000,
    retry: false,
  });

  return (
    <PinnedPage
      flush
      scroll="none"
      header={
        <ExploreHeader
          tab="logs"
          links={queryReady && <GrafanaLink source="loki" query={applied} range={range} />}
          query={
            <form
              id="logs-query"
              className="flex min-w-0 flex-1 items-center gap-2"
              onSubmit={event => {
                event.preventDefault();
                run(draft);
              }}
            >
              <IconButton size="md" label={t('logs.back')} disabled={depth === 0} onClick={() => navigate(-1)}><Undo2 size={15} aria-hidden /></IconButton>
              <div className="relative min-w-0 flex-1">
                <span aria-hidden className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 rounded bg-panel-2 px-1.5 text-[11px] leading-[18px] text-muted">LogQL</span>
                <Input type="text" aria-label={t('logs.query')} value={draft} onChange={event => setDraft(event.target.value)} spellCheck={false} className="pl-[60px] font-mono" />
              </div>
            </form>
          }
          range={<TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} onFixed={changeFixed} />}
          run={<Button type="submit" form="logs-query" variant="primary" disabled={!queryReady}>{t('explore.run')}</Button>}
        >
          {partialScope && <p role="status" className="ui-reveal m-0 text-xs text-warn [overflow-wrap:anywhere]">
            {t('scope.partial', { scope: [service, scope.namespace, scope.environment].filter(Boolean).join(' / ') })}
          </p>}
        </ExploreHeader>
      }
    >
      {!queryReady ? (
        <div className="px-4 py-5 md:px-7"><Skeleton height={24} /></div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <FacetsAside query={applied} serviceLabel={serviceLabel} range={range} runSeq={runSeq} onPick={pick} onExclude={exclude} />
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto md:overflow-hidden">
            <VolumeSection
              query={applied}
              range={range}
              runSeq={runSeq}
              pickedLevel={facetValue(applied, levelFacet, serviceLabel)}
              onPickLevel={level => pick(levelFacet, level)}
              onZoomRange={changeFixed}
              shown={
                logs.data && logs.data.items.length > 0 && (pages.page > 0 || !!logs.data.next_cursor)
                  ? { from: pages.page * pageSize + 1, to: pages.page * pageSize + logs.data.items.length }
                  : undefined
              }
            />
            <TopServicesStatsSection
              query={applied}
              serviceLabel={serviceLabel}
              range={range}
              runSeq={runSeq}
              onPickService={pick}
            />
            <LogTable logs={logs} traceSearch={exploreTabParams(params, 'logs', 'traces', serviceLabel).toString()} onReset={applied === defaultQuery ? undefined : () => run(defaultQuery)} />
            {logs.data && (pages.page > 0 || !!logs.data.next_cursor) && (
              <Pager
                page={pages.page}
                nextCursor={logs.data.next_cursor ?? ''}
                onPrev={pages.prev}
                onNext={pages.next}
                onFirst={pages.first}
                size={pageSize}
                sizes={logPageSizes}
                onSize={setPageSize}
                busy={logs.isPlaceholderData}
              />
            )}
          </div>
        </div>
      )}
    </PinnedPage>
  );
}
