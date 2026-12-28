import { useCallback, useMemo, useRef, useState } from 'react';
import { keepPreviousData, useIsFetching, useQuery, useQueryClient } from '@tanstack/react-query';
import { RefreshCw, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useExploreParams } from './exploreNavigation';
import { errorText } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { useIsAdmin } from '../../lib/session';
import { Badge, Button, ChartSkeleton, EmptyState, FilterSelect, IconButton, InfoTip, Panel, PinnedPage, Segmented, StaleStrip, Tooltip } from '../../ui';
import { buildOverlaySeries } from './anomalyOverlay';
import { defaultRangeSeconds, errorMessage, fixedRange, GrafanaLink, parseRangeSeconds, rangeToIso, Skeleton, SourceErrorState, TimeRangePicker, useAutoRefresh, useTelemetryConfig, useTimeRange, type TimeRange } from './common';
import { ExploreHeader } from './ExploreTabs';
import { hostMatcher, serviceCallsQuery } from './links';
import { coverageQuery, fetchHosts, panelsQuery, rangeQuery, refreshCapabilities, type MetricPanel } from './metricsApi';
import { TimeSeriesChart } from './TimeSeriesChart';
import { metricPanelQuery, metricSelection, type PanelHost } from './metricSelection';
import { DialectsView } from './dialects/DialectsView';
import { QueryTranslateBar } from './QueryTranslateBar';

const refreshOptions = [
  { seconds: 0, key: 'off' },
  { seconds: 30, key: 's30' },
  { seconds: 60, key: 'm1' },
  { seconds: 300, key: 'm5' },
];

const chartHeight = 150;

/** `onClose` marks the ad-hoc query card (an expression from the URL): its text is used as is, it spans the grid and can be dismissed. */
function MetricPanelCard({ panel, host, range, refreshSeq, onClose }: { panel: MetricPanel; host?: PanelHost; range: TimeRange; refreshSeq: number; onClose?: () => void }) {
  const { t } = useTranslation('telemetry');
  // Panels are identified by id; the server's title is the fallback for a panel this build has no name for.
  const title = t(`metrics.panels.${panel.id}`, { defaultValue: panel.title });
  // A different query or window has no selectable curve until its own response arrives.
  const { query, options } = useMemo(() => metricPanelQuery(panel, host, range, refreshSeq), [panel, host, range, refreshSeq]);
  const result = useQuery(options);

  let body;
  if (result.isError && !result.data) {
    body = (
      <div className="flex min-h-[120px] flex-1 items-center justify-center">
        <EmptyState compact tone="bad" title={errorMessage(result.error)} action={<Button size="sm" onClick={() => void result.refetch()}>{t('common.retry')}</Button>} />
      </div>
    );
  } else if (!result.data) {
    body = <div className="px-4 pb-4 pt-3"><ChartSkeleton height={chartHeight} /></div>;
  } else if (!result.data.series.some(s => s.points.some(([, value]) => value !== null))) {
    body = (
      <div className="flex min-h-[120px] flex-1 items-center justify-center">
        <EmptyState compact title={t('metrics.noData')} />
      </div>
    );
  } else {
    body = <TimeSeriesChart key={result.data.selection.source} title={title} {...result.data} height={chartHeight} syncKey="metrics-grid" />;
  }

  return (
    <section className={`flex min-w-0 flex-col rounded-[10px] border border-line bg-panel ${onClose ? 'ui-reveal col-span-full' : ''}`}>
      <div className="flex items-center gap-2 border-b border-panel-2 py-2 pl-3.5 pr-2">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <h2 className="truncate text-sm font-semibold leading-5">{title}</h2>
            {!onClose && <InfoTip>{query}</InfoTip>}
          </div>
          {onClose && (
            <Tooltip content={query}>
              <p tabIndex={0} className="mt-0.5 truncate rounded-sm font-mono text-[11px] leading-4 text-dim outline-offset-2">{query}</p>
            </Tooltip>
          )}
        </div>
        <GrafanaLink compact source="prometheus" query={query} range={range} label={t('common.grafana.openPanel')} />
        {onClose && <IconButton label={t('metrics.queryClose')} onClick={onClose}><X size={15} aria-hidden /></IconButton>}
      </div>
      {body}
    </section>
  );
}

/** Compares an anomaly rule's current recording rule (`value`) against its baseline upper bound (`upper`) on one chart. */
function AnomalyOverlayCard({
  title,
  valueQuery,
  upperQuery,
  unit,
  range,
  refreshSeq,
  onClose,
}: {
  title: string;
  valueQuery: string;
  upperQuery: string;
  unit: string;
  range: TimeRange;
  refreshSeq: number;
  onClose: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const displayTitle = title || t('metrics.anomalyCompare');
  const valueResult = useQuery(rangeQuery(valueQuery, range, refreshSeq));
  const upperResult = useQuery(rangeQuery(upperQuery, range, refreshSeq));
  const reading = valueResult.data ?? upperResult.data;

  const series = useMemo(
    () => buildOverlaySeries(valueResult.data?.items ?? [], upperResult.data?.items ?? [], {
      current: t('metrics.anomalyCurrent'),
      upper: t('metrics.anomalyUpper'),
    }),
    [valueResult.data, upperResult.data, t],
  );
  const hasPoints = series.some(s => s.points.some(([, value]) => value !== null));
  const curves = [[valueResult, 'metrics.anomalyCurrent'], [upperResult, 'metrics.anomalyUpper']] as const;

  let body;
  if (valueResult.isError && upperResult.isError && !valueResult.data && !upperResult.data) {
    body = (
      <div className="flex min-h-[140px] items-center justify-center">
        <EmptyState
          compact
          tone="bad"
          title={errorMessage(valueResult.error)}
          action={<Button size="sm" onClick={() => { void valueResult.refetch(); void upperResult.refetch(); }}>{t('common.retry')}</Button>}
        />
      </div>
    );
  } else if (!reading || valueResult.isPending || upperResult.isPending) {
    body = <div className="px-4 pb-4 pt-3"><ChartSkeleton height={220} /></div>;
  } else if (!hasPoints) {
    body = (
      <div className="flex min-h-[140px] items-center justify-center">
        <EmptyState compact title={t('metrics.noData')} />
      </div>
    );
  } else {
    const chart = metricSelection('anomaly', unit, reading, undefined, valueResult.data && upperResult.data);
    body = <TimeSeriesChart key={chart.selection.source} title={displayTitle} series={series} {...chart} height={220} syncKey="metrics-grid" />;
  }

  return (
    <section className="ui-reveal col-span-full flex min-w-0 flex-col rounded-[10px] border border-line bg-panel">
      <div className="flex items-center gap-2 border-b border-panel-2 py-2 pl-3.5 pr-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="truncate text-sm font-semibold leading-5">{displayTitle}</h2>
            {title && <Badge tone="info">{t('metrics.anomalyCompare')}</Badge>}
          </div>
          <Tooltip content={`${valueQuery} · ${upperQuery}`}>
            <p tabIndex={0} className="mt-0.5 truncate rounded-sm font-mono text-[11px] leading-4 text-dim outline-offset-2">
              {valueQuery} · {upperQuery}
            </p>
          </Tooltip>
        </div>
        <GrafanaLink compact source="prometheus" query={valueQuery} range={range} label={t('common.grafana.openPanel')} />
        <IconButton label={t('metrics.queryClose')} onClick={onClose}><X size={15} aria-hidden /></IconButton>
      </div>
      {(valueResult.data || upperResult.data) && curves.map(([curve, key]) => curve.isError && (
        <StaleStrip
          key={key}
          message={t('common.curveFailed', { name: t(key), reason: errorMessage(curve.error) })}
          onRetry={() => void curve.refetch()}
        />
      ))}
      {body}
    </section>
  );
}

export function MetricsPage() {
  const { t } = useTranslation('telemetry');
  const queryClient = useQueryClient();
  const isAdmin = useIsAdmin();
  const [params, setParams] = useExploreParams();
  const fixed = useMemo(() => fixedRange(params.get('from'), params.get('to')), [params]);
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);
  const [refreshSeconds, setRefreshSeconds] = useState(60);
  const [refreshSeq, setRefreshSeq] = useState(0);
  const [reprobing, setReprobing] = useState(false);
  const host = params.get('host') ?? '';
  // The panels, or how Picus reads each exporter's metrics (the 采集口径 tab).
  const view = params.get('view') === 'dialects' ? 'dialects' : 'panels';
  const dialect = params.get('dialect') ?? '';
  // Search-parameter updates can be in transit while an effect still sees the old URL.
  // Only one default can be requested per URL, and manual navigation always wins.
  const navigatingFrom = useRef<URLSearchParams | null>(null);
  const changeView = (value: string) => {
    if (value === view) return;
    navigatingFrom.current = params;
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value === 'dialects') next.set('view', value);
      else { next.delete('view'); next.delete('dialect'); }
      return next;
    });
  };
  const selectDialect = useCallback((value: string, mode: 'manual' | 'default') => {
    if (mode === 'default' && navigatingFrom.current === params) return;
    navigatingFrom.current = params;
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value) next.set('dialect', value);
      else next.delete('dialect');
      return next;
    }, { replace: true });
  }, [params, setParams]);
  // A service's call rate is a separate PromQL card. The host selector only affects host panels.
  const config = useTelemetryConfig();
  const traceMetrics = config.data?.trace_metrics;
  const service = params.get('service') ?? '';
  const namespace = params.get('namespace') ?? '';
  const environment = params.get('environment') ?? '';
  const identity = [service, namespace, environment].filter(Boolean).join(' / ');
  const explicit = params.get('query')?.trim();
  const serviceQuery = service && traceMetrics ? serviceCallsQuery(traceMetrics, service, params.get('namespace') ?? undefined, params.get('environment') ?? undefined) : '';
  const adhoc = explicit || serviceQuery;
  const adhocUpper = explicit ? params.get('upper')?.trim() : '';
  const isServiceQuery = !!serviceQuery && adhoc === serviceQuery;
  const adhocUnit = params.get('unit')?.trim() || (isServiceQuery ? 'rps' : 'number');
  const adhocTitle = params.get('title')?.trim() || (isServiceQuery ? t('metrics.serviceCalls', { service: identity }) : '');
  const adhocPanel = useMemo<MetricPanel>(() => ({ id: 'query', title: adhocTitle || t('metrics.queryTitle'), query: adhoc, unit: adhocUnit as MetricPanel['unit'], legend: '' }), [adhoc, adhocTitle, adhocUnit, t]);
  const closeAdhoc = () => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.delete('query');
      next.delete('upper');
      next.delete('unit');
      next.delete('title');
      next.delete('service');
      next.delete('namespace');
      next.delete('environment');
      next.delete('service_scope');
      return next;
    }, { replace: true });
  };
  const applyPromQL = (query: string) => {
    const clean = query.trim();
    if (!clean) return;
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.set('query', clean);
      next.delete('upper');
      next.delete('unit');
      next.delete('title');
      next.delete('service');
      next.delete('namespace');
      next.delete('environment');
      next.delete('service_scope');
      return next;
    }, { replace: true });
    refresh();
    setRefreshSeq(n => n + 1);
  };
  const changeRange = (value: number) => {
    setSeconds(value);
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.delete('from');
      next.delete('to');
      if (value === defaultRangeSeconds) next.delete('range');
      else next.set('range', String(value));
      return next;
    }, { replace: true });
  };
  const changeFixed = (window: TimeRange) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.set('from', String(window.start));
      next.set('to', String(window.end));
      next.delete('range');
      return next;
    }, { replace: true });
  };
  const changeHost = (value: string) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value) next.set('host', value);
      else next.delete('host');
      return next;
    }, { replace: true });
  };

  const panels = useQuery(panelsQuery('host'));
  // An empty set means either no host metrics or a probe that failed; the probe says which.
  const coverage = useQuery(coverageQuery);
  const hostLabel = panels.data?.host_label ?? '';
  const panelHost = useMemo(() => ({ name: host || t('metrics.allDevices'), selector: hostMatcher(hostLabel, host) }), [host, hostLabel, t]);
  // What the reader is looking at: the query they opened, else the host they picked (the panels are fixed).
  const watched = adhoc || (host && hostLabel ? `{${hostMatcher(hostLabel, host)}}` : '');
  usePageSubject(watched ? { kind: 'metric_query', id: watched, name: adhoc || host, range: rangeToIso(range) } : null);

  useAutoRefresh(refresh, fixed || view !== 'panels' ? 0 : refreshSeconds);

  const hosts = useQuery({
    queryKey: ['telemetry', 'metrics', 'hosts', hostLabel, panels.data?.host_metric, range.start, range.end, refreshSeq],
    queryFn: () => fetchHosts(range, panels.data!),
    enabled: !!hostLabel,
    staleTime: 30_000,
    retry: false,
    placeholderData: keepPreviousData,
  });
  const hostNames = hosts.data?.items ?? [];
  // A selected host that dropped out of the latest list stays selectable instead of silently switching.
  const hostOptions = [
    { value: '', label: t('metrics.allDevices') },
    ...(host && !hostNames.includes(host) ? [{ value: host, label: host }] : []),
    ...hostNames.map(name => ({ value: name, label: name })),
  ];

  const retryProbe = async () => {
    if (isAdmin) {
      setReprobing(true);
      try {
        const caps = await refreshCapabilities();
        await queryClient.cancelQueries({ queryKey: coverageQuery.queryKey });
        queryClient.setQueryData(coverageQuery.queryKey, caps);
      } catch {
        await coverage.refetch();
      } finally {
        setReprobing(false);
      }
    } else {
      await coverage.refetch();
    }
    await panels.refetch();
  };

  const handleRefresh = () => {
    refresh();
    setRefreshSeq(n => n + 1);
    if (panels.isError || coverage.isError || coverage.data?.error || panels.data?.items.length === 0) {
      void retryProbe();
    }
  };

  const rangeFetching = useIsFetching({ queryKey: ['telemetry', 'metrics', 'range'] }) > 0;
  const isRefreshing = reprobing || panels.isFetching || coverage.isFetching || hosts.isFetching || rangeFetching;
  const probeError = useMemo<{ title: string; code?: string } | null>(() => {
    const data = coverage.data;
    if (!data?.error && !data?.error_code) return null;
    if (data.error_code === 'telemetry.prometheus_not_configured') {
      return { code: 'telemetry.prometheus_not_configured', title: t('errors.prometheus_not_configured') };
    }
    return { code: data.error_code, title: errorText(data.error_code, data.error_params, data.error ?? t('common.requestFailed')) };
  }, [coverage.data, t]);

  return (
    <PinnedPage
      flush
      header={
        <ExploreHeader
          tab="metrics"
          query={
            <>
              <Segmented<'panels' | 'dialects'>
                label={t('metrics.title')}
                value={view}
                onChange={changeView}
                options={[
                  { value: 'panels', label: t('metrics.views.panels') },
                  { value: 'dialects', label: t('metrics.views.dialects') },
                ]}
              />
              {view === 'panels' && (
                <>
                  <FilterSelect label={t('metrics.device')} value={host} onChange={changeHost} options={hostOptions} />
                  {panels.data?.schema && <InfoTip>{t('metrics.schemaHint', { schema: panels.data.schema })}</InfoTip>}
                </>
              )}
            </>
          }
          range={
            view === 'panels' && (
              <>
                <TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} onFixed={changeFixed} />
                {!fixed && <FilterSelect
                  label={t('metrics.autoRefresh')}
                  value={String(refreshSeconds)}
                  onChange={value => setRefreshSeconds(Number(value))}
                  options={refreshOptions.map(option => ({ value: String(option.seconds), label: t(`metrics.refreshOptions.${option.key}`) }))}
                />}
              </>
            )
          }
          run={
            <Button variant="primary" onClick={() => (view === 'dialects' ? void retryProbe() : handleRefresh())}>
              <RefreshCw size={14} aria-hidden className={isRefreshing ? 'animate-spin' : ''} />
              {t('common.refresh')}
            </Button>
          }
        >
          {view === 'panels' && (
            <QueryTranslateBar dialect="promql" currentQuery={adhoc} onApply={applyPromQL} />
          )}
          {view === 'panels' && service && !config.isPending && !adhoc && (
            <div role="status" className="flex min-w-0 items-center gap-1 text-xs text-muted">
              <span className="[overflow-wrap:anywhere]">{t('metrics.noServiceCalls', { service: identity })}</span>
              <IconButton label={t('scope.remove', { name: identity })} onClick={closeAdhoc}><X size={13} aria-hidden /></IconButton>
            </div>
          )}
        </ExploreHeader>
      }
      scrollKey={view}
    >
      {view === 'dialects' ? (
        <div className="px-4 pb-7 pt-5 md:px-7">
          <DialectsView selected={dialect} onSelect={selectDialect} reprobing={reprobing} />
        </div>
      ) : (
      <div className="flex flex-col gap-3.5 px-4 pb-7 pt-5 md:px-7">
        {hostLabel && hosts.isError && (
          <StaleStrip message={t('common.metricHostsFailed')} onRetry={() => void hosts.refetch()} />
        )}
        {adhoc && (
          <div className="grid grid-cols-1">
            {adhocUpper ? (
              <AnomalyOverlayCard
                key={`${adhoc}::${adhocUpper}`}
                title={adhocTitle}
                valueQuery={adhoc}
                upperQuery={adhocUpper}
                unit={adhocUnit}
                range={range}
                refreshSeq={refreshSeq}
                onClose={closeAdhoc}
              />
            ) : (
              <MetricPanelCard key={adhoc} panel={adhocPanel} range={range} refreshSeq={refreshSeq} onClose={closeAdhoc} />
            )}
          </div>
        )}
        {adhoc && <h2 className="mt-1 text-sm font-semibold [overflow-wrap:anywhere]">{t('metrics.devicePanels', { host: host || t('metrics.allDevices') })}</h2>}
        {panels.isError && !panels.data ? (
          <Panel>
            <SourceErrorState error={panels.error} onRetry={() => void retryProbe()} />
          </Panel>
        ) : panels.isPending || (panels.data.items.length === 0 && coverage.isPending) ? (
          <div className="grid grid-cols-1 gap-3.5 min-[900px]:grid-cols-2">
            <Skeleton height={220} />
            <Skeleton height={220} />
          </div>
        ) : panels.data.items.length === 0 ? (
          probeError ? (
            <Panel>
              <SourceErrorState code={probeError.code} title={probeError.title} onRetry={() => void retryProbe()} />
            </Panel>
          ) : coverage.isError ? (
            <Panel>
              <SourceErrorState error={coverage.error} onRetry={() => void retryProbe()} />
            </Panel>
          ) : (
            <Panel>
              <EmptyState title={t('metrics.noPanels')} action={<Button size="sm" onClick={() => void retryProbe()}>{t('common.refresh')}</Button>} />
            </Panel>
          )
        ) : (
          <div className="grid grid-cols-1 content-start gap-3.5 min-[900px]:grid-cols-2">
            {panels.data.items.map(panel => (
              <MetricPanelCard key={panel.id} panel={panel} host={panelHost} range={range} refreshSeq={refreshSeq} />
            ))}
          </div>
        )}
      </div>
      )}
    </PinnedPage>
  );
}
