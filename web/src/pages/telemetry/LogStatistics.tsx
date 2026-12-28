import { useMemo, useState } from 'react';
import { ChevronDown, ChevronRight, MinusCircle, PanelLeftClose, PanelLeftOpen } from 'lucide-react';
import { useQueries, useQuery, type UseQueryResult } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, HierarchyTreemapChart, HorizontalBarChart, IconButton, Segmented, Tooltip, TrendComboChart, type HierarchyNode, type TrendSeries } from '../../ui';
import { errorMessage, formatTime, isErrorLevel, isWarnLevel, Skeleton, type TimeRange } from './common';
import { toLogBuckets } from './logBuckets';
import { logQueryValue, scopedLokiQuery } from './logExplore';
import { fetchFacets, fetchLogStats, fetchVolume, type LogAnalysisQuery, type LogFacetsResult } from './logsApi';
import { excludedValues, facetValue, withoutFacet } from './logqlFacets';

interface LogStatsScope {
  query: LogAnalysisQuery;
  range: TimeRange;
  runSeq: number;
}

export function logFacetsQuery({ query, range, runSeq }: LogStatsScope) {
  return {
    queryKey: ['telemetry', 'logs', 'facets', query, range.start, range.end, runSeq],
    queryFn: () => fetchFacets(query, range),
    staleTime: 30_000,
    retry: false,
  };
}

function AggregationError({ label, error, onRetry }: { label: string; error?: unknown; onRetry: () => void }) {
  const { t } = useTranslation('telemetry');
  return (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-xs leading-5 text-bad-text [overflow-wrap:anywhere]">
      <span>{label} · {error ? errorMessage(error) : t('logs.volume.incomplete')}</span>
      <Button size="sm" variant="ghost" onClick={onRetry}>{t('common.retry')}</Button>
    </div>
  );
}

export function VolumeSection({ query: request, range, runSeq, pickedLevel, onPickLevel, onZoomRange, shown, hitsTotal }: LogStatsScope & {
  pickedLevel?: string;
  onPickLevel: (level: string) => void;
  onZoomRange: (window: TimeRange) => void;
  shown?: { from: number; to: number };
  hitsTotal?: number;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [stackMode, setStackMode] = useState<'stacked' | 'percent'>('stacked');
  const query = logQueryValue(request);
  const volume = useQuery({
    queryKey: runSeq ? ['telemetry', 'logs', 'volume', request, range.start, range.end, runSeq] : ['telemetry', 'logs', 'volume', request, range.start, range.end],
    queryFn: () => fetchVolume(request, range),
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
    const mode = range.end - range.start >= 86400 ? 'date' : stepMs < 60_000 ? 'time' : 'minute';
    return buckets.map(b => formatTime(b.labelTime, timeZone, mode));
  }, [buckets, range.start, range.end, timeZone, stepMs]);
  const series = useMemo<TrendSeries[]>(() => [
    { name: t('logs.volume.levels.error'), data: buckets.map(b => b.error), type: 'bar', stack: 'volume', tone: 'bad', barMaxWidth: 24 },
    { name: t('logs.volume.levels.warn'), data: buckets.map(b => b.warn), type: 'bar', stack: 'volume', tone: 'warn', barMaxWidth: 24 },
    { name: t('logs.volume.levels.other'), data: buckets.map(b => b.other), type: 'bar', stack: 'volume', tone: 'accent', barMaxWidth: 24 },
  ], [buckets, t]);

  const incomplete = volume.data && (volume.data.coverage?.complete === false ||
    (typeof query !== 'string' && (totals.error + totals.warn + totals.other !== volume.data.count ||
      (hitsTotal !== undefined && hitsTotal !== volume.data.count))));
  if (volume.isSuccess && !incomplete && volume.data.count === 0) return null;

  const legend = [
    { key: 'error', value: 'error', swatch: 'bg-bad', count: totals.error },
    { key: 'warn', value: 'warn', swatch: 'bg-warn', count: totals.warn },
    { key: 'other', value: '', swatch: 'bg-bar', count: totals.other },
  ] as const;

  return (
    <section aria-label={t('logs.volume.label')} className="shrink-0 border-b border-panel-2 px-4 pb-2.5 pt-3 md:pl-5 md:pr-7">
      {volume.isError || incomplete ? (
        <AggregationError label={t(volume.isError ? 'logs.volume.failed' : 'logs.volume.label')} error={volume.error} onRetry={() => void volume.refetch()} />
      ) : (
        <>
          <div className="mb-1.5 flex min-h-6 flex-wrap items-center gap-3 text-[13px]">
            <span className="tabular-nums">
              {!volume.data ? '—' : shown ? (
                <>
                  <b className="font-semibold">{t('logs.volume.window', { from: shown.from, to: shown.to })}</b>
                  <span className="text-muted"> · {t(typeof query === 'string' ? 'logs.volume.about' : 'logs.volume.count', { count: volume.data.count })}</span>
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
                const start = Math.max(range.start, Math.floor((buckets[lo].time - stepMs) / 1000));
                const end = Math.min(range.end, Math.ceil(buckets[hi].time / 1000));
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

export function TopServicesStatsSection({ query: request, serviceLabel, range, runSeq, onPickService, hitsTotal }: LogStatsScope & {
  hitsTotal?: number;
  serviceLabel: string;
  onPickService: (label: string, service: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);
  const query = logQueryValue(request);
  const stats = useQuery({
    queryKey: ['telemetry', 'logs', 'stats', request, range.start, range.end, runSeq],
    queryFn: () => fetchLogStats(request, range),
    enabled: open,
    staleTime: 30_000,
    retry: false,
  });

  const services = useMemo(() => (stats.data?.services ?? []).map(entry => {
    let error = 0;
    let warn = 0;
    let other = 0;
    for (const [level, count] of Object.entries(entry.levels ?? {})) {
      if (isErrorLevel(level)) error += count;
      else if (isWarnLevel(level)) warn += count;
      else other += count;
    }
    return { service: entry.service, count: entry.count, error, warn, other };
  }), [stats.data?.services]);

  const stackedSeries = [
    { name: t('logs.volume.levels.error'), tone: 'bad' as const },
    { name: t('logs.volume.levels.warn'), tone: 'warn' as const },
    { name: t('logs.volume.levels.other'), tone: 'accent' as const },
  ];
  const topServices = services.slice(0, 10);
  const barItems = topServices.map(({ service, error, warn, other }) => ({
    key: service,
    label: service,
    values: [error, warn, other],
    detail: `${t('logs.volume.levels.error')} ${error} · ${t('logs.volume.levels.warn')} ${warn} · ${t('logs.volume.levels.other')} ${other}`,
  }));
  const errorTreemapNodes = useMemo(() => services
    .filter(entry => entry.error > 0)
    .map<HierarchyNode>(({ service, error, warn }) => ({
      key: service,
      name: service,
      value: error,
      tone: 'bad',
      detail: `${t('logs.volume.levels.error')} ${error}${warn > 0 ? ` · ${t('logs.volume.levels.warn')} ${warn}` : ''}`,
    })), [services, t]);

  if (stats.isError && stats.error instanceof ApiError && stats.error.status === 404) return null;
  const targetLabel = typeof query === 'string' ? stats.data?.service_label || serviceLabel : serviceLabel;
  const pickService = (service: string) => onPickService(targetLabel, service);
  const chartHeight = Math.max(150, Math.min(280, barItems.length * 26 + 44));
  const incomplete = stats.data && (stats.data.coverage?.complete === false || (hitsTotal !== undefined && stats.data.total !== hitsTotal) ||
    (typeof query !== 'string' && topServices.some(({ error, warn, other, count }) => error + warn + other !== count)));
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
          ) : stats.isError || incomplete ? (
            <AggregationError label={t('logs.volume.topServices')} error={stats.error} onRetry={() => void stats.refetch()} />
          ) : barItems.length === 0 ? (
            <p className="text-xs text-muted">{t('logs.volume.topServicesEmpty')}</p>
          ) : (
            <div className={errorTreemapNodes.length > 0 ? 'grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]' : undefined}>
              <HorizontalBarChart
                sourceKey="logs-top-services"
                ariaLabel={t('logs.volume.topServices')}
                items={barItems}
                stackedSeries={stackedSeries}
                height={chartHeight}
                onItemClick={pickService}
              />
              {errorTreemapNodes.length > 0 && (
                <HierarchyTreemapChart
                  sourceKey="logs-error-services-treemap"
                  title={t('logs.volume.serviceTreemap')}
                  ariaLabel={t('logs.volume.serviceTreemap')}
                  nodes={errorTreemapNodes}
                  unit={t('logs.volume.errorCount')}
                  height={chartHeight}
                  onNodeClick={pickService}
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

export function FacetsAside({ query: request, facets, serviceLabel, levelLabel, range, runSeq, onPick, onExclude }: LogStatsScope & {
  facets: UseQueryResult<LogFacetsResult>;
  serviceLabel: string;
  levelLabel: string;
  onPick: (label: string, value: string) => void;
  onExclude?: (label: string, value: string) => void;
}) {
  const { t } = useTranslation('telemetry');
  const query = logQueryValue(request);
  const lokiQuery = typeof query === 'string' ? query : '';
  const groups = (facets.data?.items ?? []).filter(group =>
    group.values.length > 0 && (typeof query === 'string' || group.label === serviceLabel || group.label === levelLabel));
  const pickedGroups = lokiQuery ? groups.filter(g => facetValue(lokiQuery, g.label, serviceLabel) !== undefined) : [];
  const unpicked = useQueries({
    queries: pickedGroups.map(group => {
      const text = withoutFacet(lokiQuery, group.label, serviceLabel);
      return logFacetsQuery({ query: typeof request === 'string' ? text : scopedLokiQuery(text), range, runSeq });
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
  const incomplete = facets.data?.coverage?.complete === false;
  const empty = facets.isSuccess && !incomplete && groups.length === 0;
  if (empty && typeof query !== 'string') return null;

  if (folded || empty) {
    return (
      <aside aria-label={t('logs.facets.label')} className={`${empty ? 'hidden md:flex' : 'flex'} shrink-0 items-center justify-between border-b border-panel-2 px-4 py-1 md:flex-col md:border-b-0 md:border-r md:py-3 md:pl-3 md:pr-1`}>
        <span className="text-xs font-medium text-muted md:hidden">{t('logs.facets.title')}</span>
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
      <div className="-mb-1 flex items-center justify-between">
        <span className="text-xs font-medium text-muted">{t('logs.facets.title')}</span>
        <IconButton label={t('logs.facets.collapse')} onClick={() => fold(true)} className="!size-6">
          <PanelLeftClose size={14} aria-hidden />
        </IconButton>
      </div>
      {facets.isError || incomplete ? (
        <AggregationError label={t(facets.isError ? 'logs.facets.failed' : 'logs.facets.label')} error={facets.error} onRetry={() => void facets.refetch()} />
      ) : facets.isPending ? (
        <div className="flex flex-col gap-2"><Skeleton height={14} /><Skeleton height={14} /><Skeleton height={14} /></div>
      ) : (
        groups.map(group => {
          const picked = typeof query === 'string' ? facetValue(query, group.label, serviceLabel)
            : group.label === serviceLabel ? query.service : query.level;
          const excluded = lokiQuery ? excludedValues(lokiQuery, group.label) : [];
          const field = group.label === serviceLabel ? 'service_name' : group.label === levelLabel ? 'detected_level' : group.label;
          const title = t(`logs.facets.fields.${field}`, { defaultValue: group.title });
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
                    {onExclude && (
                      <IconButton
                        label={t('logs.facets.exclude', { field: title, value: item.value })}
                        onClick={() => onExclude(group.label, item.value)}
                        className="!size-6 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
                      >
                        <MinusCircle size={13} aria-hidden />
                      </IconButton>
                    )}
                  </div>
                );
              })}
              {onExclude && excluded.map(value => (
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
