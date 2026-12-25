import { startTransition, useEffect, useMemo, useState } from 'react';
import { useLocation, useNavigate } from 'react-router';
import { useExploreParams } from './exploreNavigation';
import { ChevronDown, ChevronRight, MinusCircle, PanelLeftClose, PanelLeftOpen, Undo2 } from 'lucide-react';
import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, HierarchyTreemapChart, HorizontalBarChart, IconButton, Input, PinnedPage, Segmented, Tooltip, TrendComboChart, type HierarchyNode, type TrendSeries } from '../../ui';
import { errorMessage, fixedRange, GrafanaLink, isErrorLevel, isWarnLevel, Pager, useCursorPages, parseRangeSeconds, Skeleton, TimeRangePicker, formatTime, rangeToIso, useTelemetryConfig, useTimeRange, type LogSourceKind, type TimeRange } from './common';
import { ExploreHeader, exploreTabParams } from './ExploreTabs';
import { defaultLogQuery, exploreLogQuery, logIdentityLabels, logServiceScope, logServiceSelector } from './links';
import { toLogBuckets } from './logBuckets';
import { fetchFacets, fetchLogLabelValues, fetchLogs, fetchLogStats, fetchStructuredLogs, fetchVolume, logLimit, logPageSizes, type LogQueryResult, type LogRecordRef, type StructuredLogFilter, type StructuredLogSourceKind } from './logsApi';
import { excludedValues, facetValue, toggleExclude, toggleFacet, withoutFacet } from './logqlFacets';
import { LogTable } from './LogTable';
import { QueryTranslateBar } from './QueryTranslateBar';
import { LogSourceSelector, StructuredKeywordInput, StructuredLogFilterRow } from './StructuredLogBar';

export interface RetainedStructuredResult {
  key: string;
  data: LogQueryResult;
}

export function resolveRetainedStructuredData(
  isStructured: boolean,
  resetKey: string,
  retained: RetainedStructuredResult | null,
): LogQueryResult | undefined {
  return isStructured && retained?.key === resetKey ? retained.data : undefined;
}

function historyDepth(state: unknown): number {
  if (typeof state !== 'object' || state === null || !('logsDepth' in state)) return 0;
  const depth = state.logsDepth;
  return typeof depth === 'number' && Number.isInteger(depth) && depth >= 0 ? depth : 0;
}

/** The level filter the legend sets: Loki's detected_level, the label the facets count as well. */
const levelFacet = 'detected_level';

function parseSourceParam(raw: string | null): LogSourceKind | null {
  if (raw === 'loki' || raw === 'elasticsearch' || raw === 'opensearch') return raw;
  return null;
}

function parseRecordRefFromParams(params: URLSearchParams): LogRecordRef | null {
  const source = params.get('record_source');
  const index = params.get('record_index');
  const docId = params.get('record_doc_id');
  if ((source !== 'elasticsearch' && source !== 'opensearch') || !index || !docId) return null;
  return {
    source,
    index,
    doc_id: docId,
    environment: params.get('record_env') || params.get('environment') || undefined,
    timestamp: params.get('record_ts') || undefined,
  };
}

function parseStructuredFilter(params: URLSearchParams, source: StructuredLogSourceKind, boundEnv?: string): StructuredLogFilter {
  const rawIndices = params.get('indices') || params.get('index') || '';
  const indices = rawIndices
    .split(',')
    .map(item => item.trim())
    .filter(Boolean);
  const rawQ = params.get('q') ?? params.get('keyword') ?? '';
  // Do not carry a LogQL stream selector `{service_name=...}` as a literal ES keyword phrase.
  const keyword = rawQ.trim().startsWith('{') ? '' : rawQ;
  const order = params.get('order') === 'asc' ? 'asc' : 'desc';
  return {
    source,
    service: params.get('service') ?? '',
    environment: boundEnv || params.get('environment') || '',
    level: params.get('level') ?? '',
    trace_id: params.get('trace_id') ?? '',
    host: params.get('host') ?? '',
    indices,
    keyword,
    order,
  };
}

function VolumeSection({ query, range, runSeq, pickedLevel, onPickLevel, onZoomRange, shown }: {
  query: string;
  range: TimeRange;
  runSeq: number;
  pickedLevel?: string;
  onPickLevel: (level: string) => void;
  onZoomRange: (window: TimeRange) => void;
  shown?: { from: number; to: number };
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [stackMode, setStackMode] = useState<'stacked' | 'percent'>('stacked');
  const volume = useQuery({
    queryKey: runSeq ? ['telemetry', 'logs', 'volume', query, range.start, range.end, runSeq] : ['telemetry', 'logs', 'volume', query, range.start, range.end],
    queryFn: () => fetchVolume(query, range),
    placeholderData: keepPreviousData,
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
    placeholderData: keepPreviousData,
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
        <div className="ui-scroll mt-2 max-h-[38vh] overflow-y-auto">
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
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });
  const groups = (facets.data?.items ?? []).filter(group => group.values.length > 0);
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

export function LogsPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useExploreParams();
  const location = useLocation();
  const navigate = useNavigate();
  const depth = historyDepth(location.state);
  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? 'service_name';
  const defaultQuery = defaultLogQuery(serviceLabel);
  const logSources = config.data?.log_sources ?? [];
  const initialRecordRef = useMemo(() => parseRecordRefFromParams(params), [params]);

  const activeSourceKind: LogSourceKind = useMemo(() => {
    const explicit = parseSourceParam(params.get('source'));
    if (explicit) return explicit;
    if (initialRecordRef) return initialRecordRef.source;
    const rawQ = params.get('q') ?? '';
    if (rawQ.trim().startsWith('{') && logSources.some(s => s.kind === 'loki')) return 'loki';
    const def = config.data?.default_log_source;
    if (def === 'loki' || def === 'elasticsearch' || def === 'opensearch') return def;
    return 'loki';
  }, [params, initialRecordRef, logSources, config.data?.default_log_source]);

  const isStructured = activeSourceKind === 'elasticsearch' || activeSourceKind === 'opensearch';
  const activeLogSource = logSources.find(item => item.kind === activeSourceKind);

  const fromParam = params.get('from');
  const toParam = params.get('to');
  const fixed = useMemo(() => fixedRange(fromParam, toParam), [fromParam, toParam]);
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);

  // Loki identity label probing (only active in Loki mode)
  const service = !isStructured && !params.has('q') ? params.get('service') ?? '' : '';
  const requestedNamespace = service ? params.get('namespace') ?? '' : '';
  const requestedEnvironment = service ? params.get('environment') ?? '' : '';
  const serviceSelector = logServiceSelector(serviceLabel, service);
  const identity = useQueries({
    queries: logIdentityLabels.map(label => ({
      queryKey: ['telemetry', 'log-label', label, serviceSelector, range.start, range.end],
      queryFn: () => fetchLogLabelValues(label, range, serviceSelector),
      enabled: !isStructured && !config.isPending && (label === 'service_namespace' ? !!requestedNamespace : !!requestedEnvironment),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const scope = logServiceScope(params, Object.fromEntries(logIdentityLabels.map((label, index) => [label, identity[index]?.data])));
  const queryReady = isStructured
    ? !config.isPending
    : params.has('q') || (!config.isPending && !identity.some(query => query.isLoading));
  const partialScope = !isStructured && queryReady && (requestedNamespace !== scope.namespace || requestedEnvironment !== scope.environment) && !!service;

  // Loki query state
  const applied = exploreLogQuery(params, serviceLabel, scope);
  const [draft, setDraft] = useState(applied);
  useEffect(() => setDraft(applied), [applied]);

  // Structured ES/OpenSearch filter state
  const appliedStructured = useMemo<StructuredLogFilter>(
    () =>
      parseStructuredFilter(
        params,
        isStructured ? activeSourceKind : 'elasticsearch',
        activeLogSource?.environment,
      ),
    [params, isStructured, activeSourceKind, activeLogSource?.environment],
  );
  const [structuredDraft, setStructuredDraft] = useState<StructuredLogFilter>(appliedStructured);
  useEffect(() => setStructuredDraft(appliedStructured), [appliedStructured]);

  const [runSeq, setRunSeq] = useState(0);
  const subjectRange = useMemo(() => rangeToIso(range), [range]);
  const subjectId = isStructured
    ? `${activeSourceKind}:${appliedStructured.service || appliedStructured.keyword || '*'}`
    : applied;
  usePageSubject(subjectId.trim() ? { kind: 'log_query', id: subjectId, name: subjectId, range: subjectRange } : null);

  const switchSource = (nextKind: LogSourceKind) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('source', nextKind);
      next.delete('record_source');
      next.delete('record_index');
      next.delete('record_doc_id');
      next.delete('record_env');
      next.delete('record_ts');
      if (nextKind === 'loki') {
        next.delete('indices');
        next.delete('index');
        next.delete('level');
        next.delete('order');
      } else {
        const rawQ = next.get('q') ?? '';
        if (rawQ.trim().startsWith('{')) next.delete('q');
      }
      setParams(next, { state: { logsDepth: depth + 1 } });
      setRunSeq(n => n + 1);
    });
  };

  const applyTimeParams = (next: URLSearchParams) => {
    if (fixed) {
      next.set('from', String(fixed.start));
      next.set('to', String(fixed.end));
      next.delete('range');
    } else {
      next.set('range', String(seconds));
      next.delete('from');
      next.delete('to');
    }
  };

  const runLoki = (input: string) => {
    const query = input.trim();
    startTransition(() => {
      const next = new URLSearchParams(params);
      if (query !== applied || next.has('q')) next.set('q', query);
      applyTimeParams(next);
      setParams(
        next,
        query === applied ? { replace: true, state: location.state } : { state: { logsDepth: depth + 1 } },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  const runStructured = (filter: StructuredLogFilter) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('source', filter.source);
      const setOrDelete = (key: string, val?: string) => {
        const clean = (val ?? '').trim();
        if (clean) next.set(key, clean);
        else next.delete(key);
      };
      setOrDelete('service', filter.service);
      setOrDelete('environment', activeLogSource?.environment || filter.environment);
      setOrDelete('level', filter.level);
      setOrDelete('trace_id', filter.trace_id);
      setOrDelete('host', filter.host);
      setOrDelete('q', filter.keyword);
      if (filter.indices && filter.indices.length > 0) next.set('indices', filter.indices.join(','));
      else {
        next.delete('indices');
        next.delete('index');
      }
      if (filter.order === 'asc') next.set('order', 'asc');
      else next.delete('order');
      applyTimeParams(next);
      const changed = JSON.stringify(filter) !== JSON.stringify(appliedStructured);
      setParams(
        next,
        changed ? { state: { logsDepth: depth + 1 } } : { replace: true, state: location.state },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  const clearStructuredFilters = () => {
    const cleared: StructuredLogFilter = {
      source: isStructured ? activeSourceKind : 'elasticsearch',
      environment: activeLogSource?.environment ?? '',
      order: 'desc',
    };
    setStructuredDraft(cleared);
    runStructured(cleared);
  };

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

  const changeFixed = (window: TimeRange) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('from', String(window.start));
      next.set('to', String(window.end));
      next.delete('range');
      setParams(next, { state: { logsDepth: depth + 1 } });
    });
  };

  const clearInitialRecordParams = () => {
    if (!params.has('record_doc_id') && !params.has('record_index')) return;
    const next = new URLSearchParams(params);
    next.delete('record_source');
    next.delete('record_index');
    next.delete('record_doc_id');
    next.delete('record_env');
    next.delete('record_ts');
    setParams(next, { replace: true, state: location.state });
  };

  const pick = (label: string, value: string) => runLoki(toggleFacet(applied, label, value, serviceLabel));
  const exclude = (label: string, value: string) => runLoki(toggleExclude(applied, label, value, serviceLabel));

  const [pageSize, setPageSize] = useState(logLimit);
  const resetKey = isStructured
    ? JSON.stringify([activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize])
    : JSON.stringify(['loki', applied, range.start, range.end, runSeq, pageSize]);
  const pages = useCursorPages(resetKey);
  const defaultFirstPage = !runSeq && pageSize === logLimit && !pages.cursor;

  const logs = useQuery({
    queryKey: isStructured
      ? ['telemetry', 'logs', 'structured', activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize, pages.cursor]
      : defaultFirstPage
        ? ['telemetry', 'logs', 'query', applied, range.start, range.end]
        : ['telemetry', 'logs', 'query', applied, range.start, range.end, runSeq, pageSize, pages.cursor],
    queryFn: () =>
      isStructured
        ? fetchStructuredLogs(appliedStructured, range, { cursor: pages.cursor, limit: pageSize })
        : fetchLogs(applied, range, { cursor: pages.cursor, limit: pageSize }),
    enabled: queryReady,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });

  // Retain the last successful structured query rows scoped to non-cursor query params (`resetKey`),
  // so an HTTP 410 `cursor_expired` on page 2 keeps page-1 rows inspectable under the top banner.
  const [lastStructuredResult, setLastStructuredResult] = useState<RetainedStructuredResult | null>(null);
  useEffect(() => {
    if (!isStructured) {
      setLastStructuredResult(null);
      return;
    }
    if (logs.isSuccess && !logs.isPlaceholderData && logs.data) {
      setLastStructuredResult({ key: resetKey, data: logs.data });
    }
  }, [isStructured, resetKey, logs.isSuccess, logs.isPlaceholderData, logs.data]);
  const retainedStructuredData = resolveRetainedStructuredData(isStructured, resetKey, lastStructuredResult);

  const restartStructuredQuery = () => {
    setLastStructuredResult(null);
    pages.first();
    setRunSeq(n => n + 1);
  };

  return (
    <PinnedPage
      flush
      scroll="none"
      header={
        <ExploreHeader
          tab="logs"
          links={!isStructured && queryReady && <GrafanaLink source="loki" query={applied} range={range} />}
          query={
            <form
              id="logs-query"
              className="flex min-w-0 flex-1 flex-wrap items-center gap-2"
              onSubmit={event => {
                event.preventDefault();
                if (isStructured) runStructured(structuredDraft);
                else runLoki(draft);
              }}
            >
              <IconButton size="md" label={t('logs.back')} disabled={depth === 0} onClick={() => navigate(-1)}>
                <Undo2 size={15} aria-hidden />
              </IconButton>
              <LogSourceSelector sources={logSources} value={activeSourceKind} onChange={switchSource} />
              {isStructured ? (
                <StructuredKeywordInput
                  value={structuredDraft.keyword ?? ''}
                  onChange={keyword => setStructuredDraft(prev => ({ ...prev, keyword }))}
                />
              ) : (
                <div className="relative min-w-0 flex-1">
                  <span aria-hidden className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 rounded bg-panel-2 px-1.5 text-[11px] leading-[18px] text-muted">LogQL</span>
                  <Input type="text" aria-label={t('logs.query')} value={draft} onChange={event => setDraft(event.target.value)} spellCheck={false} className="pl-[60px] font-mono" />
                </div>
              )}
            </form>
          }
          range={<TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} onFixed={changeFixed} />}
          run={<Button type="submit" form="logs-query" variant="primary" disabled={!queryReady}>{t('explore.run')}</Button>}
        >
          {!isStructured && (
            <QueryTranslateBar
              dialect="logql"
              currentQuery={draft.trim() || applied}
              onApply={query => {
                setDraft(query);
                runLoki(query);
              }}
            />
          )}
          {isStructured && (
            <StructuredLogFilterRow
              draft={structuredDraft}
              onChange={patch => setStructuredDraft(prev => ({ ...prev, ...patch }))}
              activeSource={activeLogSource}
              onClear={clearStructuredFilters}
            />
          )}
          {partialScope && (
            <p role="status" className="ui-reveal m-0 text-xs text-warn [overflow-wrap:anywhere]">
              {t('scope.partial', { scope: [service, scope.namespace, scope.environment].filter(Boolean).join(' / ') })}
            </p>
          )}
        </ExploreHeader>
      }
    >
      {!queryReady ? (
        <div className="px-4 py-5 md:px-7"><Skeleton height={24} /></div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          {!isStructured && (
            <FacetsAside query={applied} serviceLabel={serviceLabel} range={range} runSeq={runSeq} onPick={pick} onExclude={exclude} />
          )}
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
            {!isStructured && (
              <>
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
              </>
            )}
            <LogTable
              logs={logs}
              retainedData={retainedStructuredData}
              structured={isStructured}
              traceSearch={exploreTabParams(params, 'logs', 'traces', serviceLabel).toString()}
              onReset={isStructured ? clearStructuredFilters : applied === defaultQuery ? undefined : () => runLoki(defaultQuery)}
              onRestartQuery={restartStructuredQuery}
              initialRecordRef={initialRecordRef}
              onClearInitialRecord={clearInitialRecordParams}
            />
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
