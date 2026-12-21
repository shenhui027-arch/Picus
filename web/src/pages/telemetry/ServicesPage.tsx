import { createContext, memo, startTransition, Suspense, useContext, useDeferredValue, useEffect, useMemo, useState, type ReactNode } from 'react';
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowDown, ArrowUp, ArrowUpDown, ChevronDown, Layers, Pause, Play, Plug, RefreshCw, ShieldCheck, SlidersHorizontal } from 'lucide-react';
import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import i18n from '../../i18n';
import { ApiError, errorText } from '../../lib/api';
import { Link, Navigate, Route, Routes, useLocation, useNavigate, useSearchParams } from 'react-router';
import { formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { AskAssistant, Badge, Button, Donut, Drawer, EmptyState, FilterSelect, HierarchyTreemapChart, HScrollStrip, InfoTip, InteractiveChartFrame, PageHeader, Pagination, Panel, PinnedPage, Popover, PopoverContent, PopoverTrigger, QuadrantScatterChart, SearchBox, Segmented, Spinner, StackBar, StaleStrip, StatusPill, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, useKept, type BubblePoint, type ChartSegment, type HierarchyNode, type Tone } from '../../ui';
import { fetchApmCoverage, hasEbpfInstrumentation } from './apmApi';
import { defaultRangeSeconds, fixedRange, formatDuration, formatTime, GrafanaExploreLink, parseRangeSeconds, rangeToIso, Skeleton, SourceErrorState, TimeRangePicker, useAutoRefresh, useTelemetryConfig, useTimeRange, type TelemetryConfig, type TimeRange, type TraceMetricNames } from './common';
import { metricsHref, scopedLogsHref, serviceCallsQuery, serviceSamplesQuery, tracesHref } from './links';
import { identityKey, servicePageQuery, ServiceRangeEnd, serviceFilters, serviceStatusKey, serviceStatusKeys, type ServiceDependency, type ServicePage, type ServiceSortKey, type ServiceStatus, type ServiceStatusKey, type ServiceSummary, type ServiceTrendWindow } from './servicesApi';
import { serviceContext } from './serviceContext';
import { ServiceTrend } from './ServiceTrend';
import { ServiceComponents } from './ServiceComponents';
import { serviceEntriesQuery } from '../devices/api';
import { assetReturnState, useAssetJump } from '../devices/AssetReturn';
import { lazyRetry } from '../../app/ErrorBoundary';
import { useAssetFocus, useAssetOrigin, type AssetOrigin } from '../devices/assetOrigin';

const ServiceDetail = lazyRetry(async () => ({ default: (await import('../devices/ServiceDetail')).ServiceDetail }));
const ServiceScopeDrawer = lazyRetry(async () => ({ default: (await import('./scope/ScopeDrawer')).ServiceScopeDrawer }));
const InstrumentationDrawer = lazyRetry(async () => ({ default: (await import('./InstrumentationDrawer')).InstrumentationDrawer }));

/** Keep an opened drawer mounted for its exit animation and focus return. */
function ServiceDrawerButton(props: { range: TimeRange; rows: ServiceSummary[] } | { instrumentation: true }) {
  const { t } = useTranslation('telemetry');
  const [open, setOpen] = useState(false);
  const mounted = useKept(open || null);
  const close = () => setOpen(false);
  return (
    <>
      {'instrumentation' in props ? (
        <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
          <Plug size={13} aria-hidden />{t('instrumentation.action')}
        </Button>
      ) : (
        <Button onClick={() => setOpen(true)}><Layers size={14} aria-hidden />{t('scope.button')}</Button>
      )}
      {mounted && (
        <Suspense fallback={open ? <Spinner size={14} /> : null}>
          {'instrumentation' in props
            ? <InstrumentationDrawer open={open} onClose={close} />
            : <ServiceScopeDrawer open={open} onClose={close} range={props.range} services={props.rows.map(item => item.name)} />}
        </Suspense>
      )}
    </>
  );
}

/** /services (the overview) and /services/:id (one service, by its topology node). */
export function ServicesRoutes() {
  const origin = useAssetOrigin();
  return (
    <Routes>
      <Route index element={<ServicesPage origin={origin} />} />
      <Route path=":id" element={<ServiceDetail />} />
      <Route path="*" element={<Navigate to="/services" replace />} />
    </Routes>
  );
}

const refreshIntervalSeconds = 30;

const statusTones: Record<ServiceStatus, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  down: 'bad',
  idle: 'neutral',
  unknown: 'neutral',
};

// Literal class names so Tailwind can see them.
const emphasis: Partial<Record<ServiceStatus, string>> = { down: 'font-semibold text-bad-text', degraded: 'font-semibold text-warn' };

/** Query Tempo only when a row is opened. Search coverage is independent of the Prometheus verdict. */
function ServiceEvidence({ service, range, metrics, timeZone }: Pick<ServiceCellProps, 'service' | 'range' | 'metrics' | 'timeZone'>) {
  const { t } = useTranslation('telemetry');
  const { name, namespace, environment } = service;
  const { fixed, pages, jump } = useContext(ServicePages)!;
  const state = { ...jump, assetRowId: pages.get(identityKey(service)) };
  const scope = { service: name, namespace, environment, from: fixed?.start, to: fixed?.end };
  const seconds = range.end - range.start;
  const coverage = useQuery({
    queryKey: ['telemetry', 'apm', 'coverage', name, namespace, environment, range.start, range.end],
    queryFn: () => fetchApmCoverage({ service: name, namespace: namespace || undefined, environment: environment || undefined }, range),
    staleTime: 60_000,
    retry: false,
  });
  const result = coverage.data;
  const status = serviceStatusKey(service);
  const historyDays = service.reason_params?.history_days;
  const historical = typeof historyDays === 'number';
  const trafficUnknown = status === 'trafficUnknown';
  const check = historical ? 'history' : service.reason_code === 'no_inbound_requests' ? 'outbound'
    : status === 'idle' ? 'idle' : trafficUnknown || service.reason_code === 'metrics_stale' ? 'samples'
    : status === 'unknown' ? 'query' : status === 'down' || status === 'degraded' ? 'failure' : undefined;
  return (
    <div className={`flex flex-col leading-5 [overflow-wrap:anywhere] ${trafficUnknown ? 'gap-3 p-4 text-sm sm:p-5' : 'gap-2 text-xs'}`}>
      <strong className="font-medium text-fg">{[name, namespace, environment].filter(Boolean).join(' · ')}</strong>
      {trafficUnknown && (
        <span className="text-xs text-muted tabular-nums">
          {formatTime(range.start * 1000, timeZone, 'date')} – {formatTime(range.end * 1000, timeZone, 'date')}
        </span>
      )}
      {check && <span>{t(`services.check.${check}`, { days: historyDays })}</span>}
      {(trafficUnknown || service.last_inbound_sample) && (
        <div className="flex flex-wrap justify-between gap-x-3 text-xs tabular-nums text-muted">
          <span>{t('services.check.lastSample')}</span>
          {service.last_inbound_sample
            ? <time dateTime={service.last_inbound_sample}>{formatTime(Date.parse(service.last_inbound_sample), timeZone, 'date')}</time>
            : <span>{t('services.check.notFound')}</span>}
        </div>
      )}
      <div className="flex flex-wrap gap-x-4 gap-y-1 font-medium text-accent-fg [&_a]:inline-flex [&_a]:items-center pointer-coarse:[&_a]:min-h-11">
        {metrics && <Link state={state} to={metricsHref(serviceCallsQuery(metrics, name, namespace, environment), seconds, scope)}>{t('services.check.inbound')}</Link>}
        {trafficUnknown && metrics && <Link state={state} to={metricsHref(serviceSamplesQuery(metrics, name, namespace, environment), seconds, scope)}>{t('services.check.byKind')}</Link>}
        {historical && <Link state={state} to={tracesHref(name, undefined, { ...scope, from: range.end - historyDays * 86400, to: range.end, serviceScope: true })}>{t('services.check.historyTraces', { days: historyDays })}</Link>}
        <Link state={state} to={tracesHref(name, seconds, { ...scope, serviceScope: true })}>{t('services.check.traces')}</Link>
        <Link state={state} to={scopedLogsHref(scope, seconds)}>{t('services.check.logs')}</Link>
      </div>
      {trafficUnknown && <div><ServiceDrawerButton instrumentation /></div>}
      {coverage.isError && (
        <StaleStrip message={result ? undefined : t('services.check.unavailable')} onRetry={() => void coverage.refetch()} />
      )}
      {result ? (
        <>
          <span>{t(result.search_limit_reached ? 'apm.traceMatchesLimited' : 'apm.traceMatches', { traces: result.traces_found })} · {t('apm.samplingUnknown')}</span>
          {hasEbpfInstrumentation(result.instrumentation) && (
            <span><Badge tone="info"><ShieldCheck size={12} aria-hidden />{t('apm.ebpf')}</Badge></span>
          )}
          <span className="text-muted">{t('apm.redObserved')}</span>
        </>
      ) : !coverage.isError && <Skeleton height={36} />}
    </div>
  );
}

// Only the non-ok dependency states are ever listed; literal class names so Tailwind can see them.
const dependencyClasses: Partial<Record<ServiceDependency['status'], string>> = {
  down: 'text-bad',
  degraded: 'text-warn',
  unknown: 'text-dim',
  idle: 'text-dim',
};
const maxListedDependencies = 3;

function dependencySummary(all: ServiceDependency[], t: TFunction<'telemetry'>) {
  if (!all.length) return null;
  const label = (dependency: ServiceDependency) => [dependency.name, dependency.namespace, dependency.environment].filter(Boolean).join(' · ');
  const full = all.map(label).join(', ');
  // Problems first, then the ones we simply know nothing about.
  const rank = (dependency: ServiceDependency) => (dependency.status === 'down' ? 0 : dependency.status === 'degraded' ? 1 : 2);
  const listed = all.filter(dependency => dependency.status !== 'ok').sort((a, b) => rank(a) - rank(b));
  if (listed.length === 0) {
    return (
      <Tooltip content={full}>
        <span className="text-muted">{t('services.dependencies.allOk', { count: all.length })}</span>
      </Tooltip>
    );
  }
  return (
    <Tooltip content={full}>
      <span className="flex flex-col">
        {listed.slice(0, maxListedDependencies).map(dependency => (
          <span key={JSON.stringify([dependency.environment, dependency.namespace, dependency.name])} className={dependencyClasses[dependency.status]}>
            {label(dependency)} {t(`services.dependencies.status.${dependency.status as 'down' | 'degraded' | 'unknown' | 'idle'}`)}
          </span>
        ))}
        {listed.length > maxListedDependencies && <span className="text-dim">{t('services.dependencies.more', { count: listed.length - maxListedDependencies })}</span>}
      </span>
    </Tooltip>
  );
}

function Metric({ value, highlight, children }: { value: number | null; highlight?: ServiceStatus; children: string }) {
  // A traced service can still lack a value (e.g. no latency histogram).
  if (value === null) return <Td className="hidden text-right text-dim @[640px]:table-cell">—</Td>;
  return <Td className={`hidden text-right @[640px]:table-cell ${highlight ? emphasis[highlight] ?? '' : ''}`}>{children}</Td>;
}

const statusDot: Record<ServiceStatusKey, string> = { down: 'bg-bad', degraded: 'bg-warn', ok: 'bg-ok', idle: 'bg-dim', trafficUnknown: 'bg-dim', unknown: 'bg-dim' };

function ChipCount({ label, count, dot }: { label: string; count: number; dot?: string }) {
  return (
    <>
      {dot && <span aria-hidden className={`size-1.5 rounded-full ${dot}`} />}
      {label}
      <span className="tabular-nums opacity-70">{formatNumber(count)}</span>
    </>
  );
}

function serviceReasonKey(code: string, params: Record<string, unknown> | undefined) {
  if (code === 'no_recent_samples' && typeof params?.history_days === 'number') return 'historical';
  if ((code === 'no_recent_samples' || code === 'metrics_stale') && typeof params?.minutes === 'number') return 'no_recent_samples_ago';
  return code === 'service_offline' && typeof params?.since === 'string' ? 'service_offline_since' : code;
}

/** The values of a status reason, ready for the sentence: a list of services becomes one phrase in the user's language. */
function reasonValues(service: ServiceSummary, timeZone: string | undefined) {
  const params = service.reason_params;
  if (service.reason_code === 'error_rate') {
    // The reason carries a rounded percentage string. Prefer the original ratio when available.
    if (service.error_rate != null) return { percent: formatPercent(service.error_rate) };
    const percent = params?.percent;
    const fallback = typeof percent === 'string' && percent.trim() ? Number(percent) : percent;
    return { percent: formatPercent(typeof fallback === 'number' ? fallback : null, 'percent') };
  }
  const names = Array.isArray(params?.names) ? new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(params.names.map(String)) : undefined;
  const since = typeof params?.since === 'string' ? formatTime(Date.parse(params.since), timeZone, 'date') : undefined;
  return { ...params, names, since };
}

/** The values of a page warning; a data source's failure inside one is worded like any other error. */
function warningValues(params: Record<string, unknown> | null | undefined) {
  // trace_metrics_stale says "over N minutes" when the series were never seen in the window.
  const context = params?.over === true ? 'over' : undefined;
  if (typeof params?.error_code !== 'string') return { ...params, context };
  return { ...params, context, error: errorText(params.error_code, params.error_params as Record<string, unknown> | null, String(params.error ?? '')) };
}

function rateNumber(rps: number) {
  return formatNumber(rps, rps < 0.1 ? { minimumFractionDigits: 2, maximumFractionDigits: 2 } : { maximumFractionDigits: 1 });
}

function StatCell({ label, value, sub, tone }: { label: string; value: ReactNode; sub?: string; tone?: 'bad' | 'warn' }) {
  return (
    <div className="flex w-[156px] shrink-0 snap-start flex-col gap-1 px-3 py-2.5 sm:w-auto sm:min-w-0 sm:shrink">
      <span className="truncate text-xs text-muted">{label}</span>
      <span className={`text-base font-semibold leading-6 tabular-nums [overflow-wrap:anywhere] sm:text-xl sm:leading-7 ${tone === 'bad' ? 'text-bad-text' : tone === 'warn' ? 'text-warn' : 'text-fg'}`}>{value}</span>
      <span title={sub} className="hidden truncate text-xs leading-4 text-muted sm:block">{sub ?? ' '}</span>
    </div>
  );
}

/** The traced services at a glance: how many and how they are, total traffic, overall error rate, the slowest. */
const statusKeyTone: Record<ServiceStatusKey, Tone> = {
  down: 'bad',
  degraded: 'warn',
  ok: 'ok',
  idle: 'neutral',
  trafficUnknown: 'neutral',
  unknown: 'neutral',
};

const ServiceStats = memo(function ServiceStats({ data, onPickStatus }: { data: ServicePage; onPickStatus?: (status: ServiceStatusKey) => void }) {
  const { t } = useTranslation('telemetry');
  const { count, rps, error_rate: errorRate, busiest, worst, worst_error_rate: worstRate, slowest, p99_seconds: p99 } = data.stats;
  const { down = 0, degraded = 0 } = data.status_counts;
  const statusEntries = serviceStatusKeys
    .map(key => ({ key, value: data.status_counts[key] ?? 0 }))
    .filter(entry => entry.value > 0);
  const segments: ChartSegment[] = statusEntries.map(entry => ({
    value: entry.value,
    tone: statusKeyTone[entry.key],
    label: t(`services.status.${entry.key}`),
  }));
  return (
    <section aria-label={t('services.stats.label')} className="overflow-hidden rounded-[10px] border border-line bg-panel">
      <HScrollStrip className="gap-0 divide-x divide-line sm:grid sm:grid-cols-4 sm:overflow-visible">
        <div className="flex w-[168px] shrink-0 snap-start flex-col gap-1.5 px-3 py-2.5 sm:w-auto sm:min-w-0 sm:shrink">
          <span className="truncate text-xs text-muted">{t('services.stats.services')}</span>
          <div className="flex items-center justify-between gap-2">
            <div className="min-w-0">
              <span className={`block text-base font-semibold leading-6 tabular-nums [overflow-wrap:anywhere] sm:text-xl sm:leading-7 ${down > 0 ? 'text-bad-text' : degraded > 0 ? 'text-warn' : 'text-fg'}`}>
                {formatNumber(count)}
              </span>
              {down + degraded > 0 && (
                <span className="hidden truncate text-xs leading-4 text-muted sm:block">
                  {`${t('services.status.down')} ${down} · ${t('services.status.degraded')} ${degraded}`}
                </span>
              )}
            </div>
            {segments.length > 0 && (
              <Donut
                subject={t('services.stats.services')}
                size={42}
                thickness={5}
                segments={segments}
                onSegment={onPickStatus ? idx => {
                  const hit = statusEntries[idx];
                  if (hit) onPickStatus(hit.key);
                } : undefined}
              />
            )}
          </div>
          {segments.length > 0 && <StackBar subject={t('services.stats.services')} segments={segments} />}
        </div>
        <StatCell
          label={t('services.stats.requests')}
          value={rps === null ? '—' : <>{rateNumber(rps)}<span className="ml-1 inline-block whitespace-nowrap text-xs font-medium text-muted">{t('services.rateUnit')}</span></>}
          sub={busiest ? t('services.stats.most', { name: busiest }) : undefined}
        />
        <StatCell
          label={t('services.stats.errorRate')}
          value={formatPercent(errorRate)}
          tone={errorRate !== null && errorRate >= 0.05 ? 'bad' : errorRate !== null && errorRate >= 0.01 ? 'warn' : undefined}
          sub={worst && worstRate !== null ? t('services.stats.highest', { name: worst, value: formatPercent(worstRate) }) : undefined}
        />
        <StatCell label={t('services.stats.p99')} value={p99 === null ? '—' : formatDuration(p99 * 1000)} sub={slowest || undefined} />
      </HScrollStrip>
    </section>
  );
});

// The asset lookup finishes after the metrics. Only links need to re-render when it resolves.
const ServicePages = createContext<{ pages: ReadonlyMap<string, number>; from: string; search: string; fixed?: TimeRange; jump: ReturnType<typeof useAssetJump> } | null>(null);

function ServiceLink({ service, seconds }: { service: ServiceSummary; seconds: number }) {
  const { name, namespace, environment } = service;
  const { pages, from, search, fixed, jump } = useContext(ServicePages)!;
  const id = pages.get(identityKey(service));
  return (
    <Link
      to={id ? `/services/${id}?${search}` : tracesHref(name, seconds, { namespace, environment, serviceScope: true, from: fixed?.start, to: fixed?.end })}
      state={id ? { from, rowId: id } : jump}
      className="min-w-0 font-mono text-[13px] font-medium text-fg motion-fast transition-colors hover:text-accent-fg"
    >{name}</Link>
  );
}

// Grafana configuration can arrive after the metrics. Only insert the links at that point.
const ServiceGrafana = createContext<TelemetryConfig | undefined>(undefined);

function ServiceGrafanaLink({ service, metrics, range }: { service: ServiceSummary; metrics: TraceMetricNames; range: TimeRange }) {
  const config = useContext(ServiceGrafana);
  return config ? (
    <GrafanaExploreLink compact config={config} source="prometheus" range={range}
      query={serviceCallsQuery(metrics, service.name, service.namespace, service.environment, false)} />
  ) : null;
}

interface ServiceCellProps {
  service: ServiceSummary;
  range: TimeRange;
  trendWindow?: ServiceTrendWindow;
  metrics?: TraceMetricNames;
  timeZone?: string;
  assistantRange: ReturnType<typeof rangeToIso>;
  labels: Record<'requests' | 'errorRate' | 'p99' | 'instances' | 'dependencies' | 'noDependencies' | 'instancesHint' | 'demo', string> & {
    t: TFunction<'telemetry'>;
    statuses: Record<ServiceStatusKey, string>;
  };
}

/** Keep a native keyboard trigger until the first activation, then let Radix own focus and dismissal. */
function ServiceStatusButton({ service, range, metrics, timeZone, labels }: Pick<ServiceCellProps, 'service' | 'range' | 'metrics' | 'timeZone' | 'labels'>) {
  const { t, statuses } = labels;
  const [activated, setActivated] = useState(false);
  const status = serviceStatusKey(service);
  const trafficUnknown = status === 'trafficUnknown';
  const mounted = useKept(activated || null);
  const { reason_code: code, reason_params: params } = service;
  const reason = code && t(`services.reasons.${serviceReasonKey(code, params)}`, { ...reasonValues(service, timeZone), defaultValue: code });
  const button = (
    <button
      type="button"
      {...((trafficUnknown || !activated) && { 'aria-haspopup': 'dialog' as const, 'aria-expanded': activated, onClick: () => setActivated(true) })}
      className="group/status inline-flex min-h-8 max-w-full items-center justify-center rounded motion-fast transition-colors hover:text-accent-fg pointer-coarse:min-h-11"
    >
      <span className="sr-only">{t('services.check.label', { name: service.name })}</span>
      <Badge tone={statusTones[service.status]} className="min-w-[min(5rem,100%)] max-w-full whitespace-nowrap">
        {statuses[status]}
        <ChevronDown size={12} aria-hidden className="shrink-0 motion-fast transition-transform group-data-[state=open]/status:rotate-180" />
      </Badge>
      {reason && <span className="sr-only">{reason}</span>}
    </button>
  );
  const trigger = reason ? <Tooltip content={reason}>{button}</Tooltip> : button;
  if (trafficUnknown) {
    return (
      <>
        {trigger}
        {mounted && (
          <Drawer open={activated} onClose={() => setActivated(false)} width="w-[min(28rem,100vw)]"
            title={statuses.trafficUnknown} meta={<span className="text-sm text-muted">{reason}</span>}>
            <ServiceEvidence service={service} range={range} metrics={metrics} timeZone={timeZone} />
          </Drawer>
        )}
      </>
    );
  }
  if (!activated) return trigger;
  return (
    <Popover defaultOpen>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent align="center" className="w-[min(20rem,calc(100vw-2rem))]">
        {reason && <p className="mb-1 text-xs font-medium [overflow-wrap:anywhere]">{reason}</p>}
        <ServiceEvidence service={service} range={range} metrics={metrics} timeZone={timeZone} />
      </PopoverContent>
    </Popover>
  );
}

const ServiceCells = memo(function ServiceCells({ service, range, trendWindow, metrics, timeZone, assistantRange, labels }: ServiceCellProps) {
  const { t } = labels;
  const rps = service.rps === null ? '—' : t('services.rate', { value: rateNumber(service.rps) });
  const errors = formatPercent(service.error_rate);
  const p99 = service.p99_seconds === null ? '—' : formatDuration(service.p99_seconds * 1000);
  const instances = service.instances === null ? '—' : formatNumber(service.instances);
  const dependencies = dependencySummary(service.dependencies, t);
  const scope = [service.namespace, service.environment].filter(Boolean).join(' · ');
  return (
    <>
      <Td>
        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
          <ServiceLink service={service} seconds={range.end - range.start} />
          {service.environment === 'demo' && <StatusPill tone="info">{labels.demo}</StatusPill>}
          {metrics && <ServiceGrafanaLink service={service} metrics={metrics} range={range} />}
          <span className="-my-1 shrink-0 [@media(hover:hover)]:opacity-0 motion-fast transition-opacity [@media(hover:hover)]:focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100">
            <AskAssistant subject={{ kind: 'service', id: service.name, name: service.name, range: assistantRange }} />
          </span>
        </div>
        {scope && <span className="block text-xs leading-4 text-muted">{scope}</span>}
        <div className="mt-1 flex flex-wrap gap-x-2 text-xs text-muted @[640px]:hidden">
          <span>{labels.requests} {rps}</span>
          <span>{labels.errorRate} {errors}</span>
          <span>{labels.p99} {p99}</span>
        </div>
        <div className="text-xs text-muted @[800px]:hidden">{labels.instances} {instances}</div>
        {service.trend.length > 0 && <div className="mt-1 flex items-center gap-2 text-xs text-muted @[1000px]:hidden">
          <span>{labels.errorRate}</span>
          <ServiceTrend compact service={service} range={range} trendWindow={trendWindow} timeZone={timeZone} />
        </div>}
        {dependencies && <div className="text-xs text-muted @[1000px]:hidden">{labels.dependencies} {dependencies}</div>}
      </Td>
      <Td className="text-center"><ServiceStatusButton key={serviceStatusKey(service)} labels={labels} service={service} range={range} metrics={metrics} timeZone={timeZone} /></Td>
      <Metric value={service.rps}>{rps}</Metric>
      <Metric value={service.error_rate} highlight={service.reason_code === 'error_rate' ? service.status : undefined}>{errors}</Metric>
      <Metric value={service.p99_seconds} highlight={service.reason_code === 'slow_p99' ? service.status : undefined}>{p99}</Metric>
      <Td className="hidden pl-4 @[1000px]:table-cell"><div className="flex justify-center"><ServiceTrend service={service} range={range} trendWindow={trendWindow} timeZone={timeZone} /></div></Td>
      <Td className="hidden text-right @[800px]:table-cell">
        {service.instances === null ? <Tooltip content={labels.instancesHint}><span className="text-dim" aria-label={labels.instancesHint}>—</span></Tooltip> : instances}
      </Td>
      <Td className="hidden text-muted @[1000px]:table-cell">
        {dependencies ?? <span className="text-dim">{labels.noDependencies}</span>}
      </Td>
    </>
  );
});

// Resolving asset links should not render the filters, statistics and table header again.
const ServiceRows = memo(function ServiceRows({ rows, nodesResolved, range, trendWindow, metrics, timeZone, origin, placeholder, frozen }:
  Omit<ServiceCellProps, 'service' | 'assistantRange' | 'labels'> & { rows: ServiceSummary[]; nodesResolved: boolean; origin: AssetOrigin; placeholder: boolean; frozen: boolean }) {
  const { t } = useTranslation('telemetry');
  const labels = useMemo(() => ({
    t,
    statuses: Object.fromEntries(serviceStatusKeys.map(key => [key, t(`services.status.${key}`)])) as Record<ServiceStatusKey, string>,
    instancesHint: t('services.instancesHint'),
    demo: t('common.demo'),
    requests: t('services.table.requests'),
    errorRate: t('services.table.errorRate'),
    p99: t('services.table.p99'),
    instances: t('services.table.instances'),
    dependencies: t('services.table.dependencies'),
    noDependencies: t('services.dependencies.none'),
  }), [t]);
  const assistantRange = useMemo(() => rangeToIso(range), [range]);
  const keys = useMemo(() => rows.map(identityKey), [rows]);
  const entries = useQuery(serviceEntriesQuery(nodesResolved ? [] : keys));
  const pages = useMemo(() => {
    if (!nodesResolved) return new Map((entries.data?.items ?? []).map(entry => [identityKey(entry), entry.id]));
    const links = new Map<string, number>();
    rows.forEach((service, index) => {
      if (service.node_id) links.set(keys[index], service.node_id);
    });
    return links;
  }, [nodesResolved, rows, keys, entries.data]);
  const { pathname, search } = useLocation();
  const links = useMemo(() => {
    const context = serviceContext(new URLSearchParams(search));
    const fixed = frozen ? range : undefined;
    if (fixed) {
      context.set('from', String(fixed.start));
      context.set('to', String(fixed.end));
    } else {
      context.set('range', String(range.end - range.start));
    }
    return { pages, from: pathname + search, search: context.toString(), fixed, jump: assetReturnState(pathname, search) };
  }, [pages, pathname, search, frozen, range]);

  useAssetFocus(origin, !placeholder && (nodesResolved || !!entries.data));
  return (
    <ServicePages.Provider value={links}>
      {!nodesResolved && entries.isError && (
        <Tr>
          <Td colSpan={8}>
            <StaleStrip message={t('common.assetLookupFailed')} onRetry={() => void entries.refetch()} />
          </Td>
        </Tr>
      )}
      {rows.map((service, index) => {
        const key = keys[index];
        return (
          <Tr key={key} data-asset-row={pages.get(key)} className="group align-middle">
            <ServiceCells service={service} range={range} trendWindow={trendWindow} metrics={metrics} timeZone={timeZone}
              assistantRange={assistantRange} labels={labels} />
          </Tr>
        );
      })}
    </ServicePages.Provider>
  );
});

// Topology identities include services without trace samples. Keep them out of traffic totals.
function ServiceDirectory({ initial }: { initial: string }) {
  const { t } = useTranslation('telemetry');
  const { pathname, search } = useLocation();
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState('');
  const [page, setPage] = useState(1);
  const nodes = useQuery({ ...serviceEntriesQuery([]), enabled: open });
  const matched = useMemo(() => {
    const needle = filter.trim().toLowerCase();
    return (nodes.data?.items ?? []).filter(item =>
      [item.name, item.namespace, item.environment].some(value => value?.toLowerCase().includes(needle))
    ).sort((a, b) => a.name.localeCompare(b.name) || a.id - b.id);
  }, [filter, nodes.data]);
  const size = 40;
  const offset = Math.max(0, Math.min(page, Math.ceil(matched.length / size)) - 1) * size;
  const context = serviceContext(new URLSearchParams(search));
  return <>
    <Button onClick={() => { setFilter(initial); setPage(1); setOpen(true); }}>{t('services.directory')}</Button>
    <Drawer open={open} onClose={() => setOpen(false)} title={t('services.directory')}
      meta={t('services.directoryHint')} width="w-[min(30rem,100vw)]"
      footer={nodes.data && <Pagination page={page} onPage={setPage} total={matched.length} pageSize={size} />}>
      <div className="sticky top-0 z-10 bg-panel p-4">
        <SearchBox value={filter} onChange={value => { setFilter(value); setPage(1); }}
          label={t('services.search.label')} placeholder={t('services.search.placeholder')} />
      </div>
      {nodes.isError && <StaleStrip message={t('common.assetLookupFailed')} onRetry={() => void nodes.refetch()} />}
      {nodes.isPending && (
        <div role="status" aria-label={t('common.loading')} className="flex flex-col gap-2.5 p-4">
          {Array.from({ length: 6 }, (_, idx) => (
            <span key={idx} className="ui-skeleton h-9 w-full rounded-md" />
          ))}
        </div>
      )}
      {nodes.data && !matched.length && <EmptyState title={t('services.directoryEmpty')} />}
      {matched.slice(offset, offset + size).map(item => (
        <Link key={item.id} to={{ pathname: '/services/' + item.id, search: context.toString() }}
          state={{ from: pathname + search, rowId: item.id }}
          className="motion-fast flex items-center justify-between gap-3 border-b border-line px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2">
          <span className="min-w-0 [overflow-wrap:anywhere]">
            <span className="font-mono font-medium">{item.name}</span>
            <span className="block text-xs text-muted">{[item.namespace, item.environment].filter(Boolean).join(' · ')}</span>
          </span>
          <span className="shrink-0 text-xs tabular-nums text-dim">#{item.id}</span>
        </Link>
      ))}
    </Drawer>
  </>;
}

function ServicesPage({ origin }: { origin: AssetOrigin }) {
  const jump = useAssetJump();
  const telemetry = useTelemetryConfig().data;
  const config = telemetry?.grafana_url && telemetry.explore.prometheus ? telemetry : undefined;
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const fixed = fixedRange(params.get('from'), params.get('to'));
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed, useContext(ServiceRangeEnd));
  const [chartView, setChartView] = useState<'scatter' | 'treemap'>('scatter');
  const [refreshSeq, setRefreshSeq] = useState(0);
  const [pin, setPin] = useState<{ range: TimeRange; token: string }>();
  const snapshot = pin?.range.start === range.start && pin.range.end === range.end ? pin.token : undefined;
  const search = params.get('q') ?? '';
  const filters = useMemo(() => serviceFilters(params), [params]);
  const { namespace, sort: sortKey, statuses } = filters;
  const sortDesc = filters.order === 'desc';
  // Keep the URL and text field immediate, but avoid a telemetry request for each keystroke.
  const [settled, setSettled] = useState(filters.q);
  useEffect(() => {
    if (settled === filters.q) return;
    const timer = window.setTimeout(() => setSettled(filters.q), 250);
    return () => window.clearTimeout(timer);
  }, [filters.q, settled]);
  // Reset scroll once per applied search, not for each intermediate URL.
  const scrollKey = useMemo(() => {
    const applied = new URLSearchParams(params);
    applied.delete('q');
    if (settled) applied.set('q', settled);
    return applied.toString();
  }, [params, settled]);
  const update = (changes: Record<string, string>) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
    setParams(next, { replace: true });
  };
  // The components below the table follow the filter only when it asks for trouble.
  const onlyAbnormal = statuses.length > 0 && statuses.every(status => status === 'down' || status === 'degraded');
  const setStatuses = (value: ServiceStatusKey[]) => {
    update({ status: value.length === 2 && value.includes('down') && value.includes('degraded') ? 'abnormal' : value.join(',') });
  };
  const changeRange = (value: number) => startTransition(() => {
    setPin(undefined);
    setSeconds(value);
    update({ range: value === defaultRangeSeconds ? '' : String(value), from: '', to: '' });
  });
  const freeze = () => startTransition(() => {
    setPin({ range, token: 'create' });
    // Returning from a detail restores the time window, without putting a private snapshot token in the URL.
    const next = new URLSearchParams(params);
    next.set('from', String(range.start));
    next.set('to', String(range.end));
    setParams(next, { replace: true });
  });
  const manualRefresh = () => {
    setPin(undefined);
    refresh();
    setRefreshSeq(n => n + 1);
  };
  const resume = () => startTransition(() => {
    const next = new URLSearchParams(params);
    next.delete('from');
    next.delete('to');
    setParams(next, { replace: true });
    manualRefresh();
  });
  const clearFilters = () => update({ q: '', namespace: '', status: '' });

  useAutoRefresh(refresh, snapshot || fixed ? 0 : refreshIntervalSeconds);

  const queryClient = useQueryClient();
  const services = useQuery({
    ...servicePageQuery(range, filters, refreshSeq, snapshot),
    enabled: settled === filters.q,
    placeholderData: keepPreviousData,
  });
  // Let React yield while building a cold table. Keep the rows and their time
  // window together, and never defer removals, cached pages or snapshot changes.
  const readyToMount = useDeferredValue(!!services.data);
  const data = readyToMount ? services.data : undefined;
  const expired = services.error instanceof ApiError && services.error.code === 'telemetry.snapshot_expired';
  useEffect(() => {
    if (!data || services.isPlaceholderData) return;
    const token = data.snapshot;
    if (snapshot === 'create' && token) setPin({ range, token });
    if (data.page === filters.page && token === snapshot) return;
    // An out-of-range request already returned the last page. Correcting the URL must not fetch it again.
    queryClient.setQueryData(servicePageQuery(range, { ...filters, page: data.page }, refreshSeq, token).queryKey, data, { updatedAt: services.dataUpdatedAt });
    if (data.page === filters.page) return;
    const next = new URLSearchParams(params);
    if (data.page > 1) next.set('page', String(data.page));
    else next.delete('page');
    setParams(next, { replace: true });
  }, [data, filters, services.isPlaceholderData, services.dataUpdatedAt, queryClient, range, refreshSeq, snapshot, params, setParams]);
  // Keep links and evidence on the displayed response until the new window arrives.
  const trendWindow = data?.trend_window;
  const shownStart = trendWindow ? trendWindow.start_ms / 1000 : range.start;
  const shownEnd = trendWindow ? trendWindow.end_ms / 1000 : range.end;
  const shownRange = useMemo(() => ({ start: shownStart, end: shownEnd }), [shownStart, shownEnd]);
  const frozen = !!fixed || !!snapshot;
  const shownSeconds = shownEnd - shownStart;
  const traceMetrics = data?.trace_metrics;
  const rows = data?.items ?? [];
  const namespaces = data?.namespaces;
  const namespaceOptions = useMemo(() => {
    if (!namespaces) return null;
    const names = namespace && !namespaces.includes(namespace) ? [namespace, ...namespaces] : namespaces;
    if (!names.length) return null;
    return [
      { value: '', label: t('common.all') },
      ...names.map(name => ({ value: name, label: name })),
    ];
  }, [namespace, namespaces, t]);

  const sortHeader = (key: ServiceSortKey, label: string, className = '') => {
    const active = sortKey === key;
    const desc = active ? !sortDesc : key !== 'name';
    const Icon = active ? (sortDesc ? ArrowDown : ArrowUp) : ArrowUpDown;
    return (
      <Th className={className} aria-sort={active ? (sortDesc ? 'descending' : 'ascending') : undefined}>
        <button type="button" onClick={() => update({ sort: key, order: desc ? 'desc' : 'asc' })} className="inline-flex items-center gap-1 hover:text-fg">
          {label}<Icon aria-hidden size={12} className={active ? '' : 'opacity-45'} />
        </button>
      </Th>
    );
  };

  const count = (status: ServiceStatusKey) => data?.status_counts[status] ?? 0;
  const showComponents = !!data?.components.length && !namespace;
  const counts = data?.component_counts;
  const groups = counts ? Object.values(counts.roles).filter(Boolean).length + Number(counts.down + counts.partial > 0) : 0;
  const summaryColumns = !showComponents ? '' : groups === 1 ? 'xl:grid-cols-[minmax(0,3fr)_minmax(0,1fr)]'
    : groups === 2 ? 'xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]' : 'xl:grid-cols-[minmax(0,1.65fr)_minmax(0,1fr)]';

  const ready = !!data && (data.service_count > 0 || data.components.length > 0);
  const toggleStatus = (status: ServiceStatusKey) => {
    setStatuses(statuses.length === 1 && statuses[0] === status ? [] : [status]);
  };
  const scatterPoints: BubblePoint[] = useMemo(() => rows
    .filter(s => s.p99_seconds !== null && s.error_rate !== null)
    .map(s => {
      const p99Ms = s.p99_seconds! * 1000;
      const errPct = s.error_rate! * 100;
      const rpsText = s.rps !== null ? `${rateNumber(s.rps)} ${t('services.rateUnit')}` : '—';
      return {
        key: identityKey(s),
        label: s.name,
        x: Number(p99Ms.toFixed(2)),
        y: Number(errPct.toFixed(2)),
        size: s.rps ?? undefined,
        tone: statusTones[s.status],
        detail: `P99 ${formatDuration(p99Ms)} · ${formatPercent(s.error_rate)} · ${rpsText}`,
      };
    }), [rows, t]);
  const scatterLogX = useMemo(() => {
    if (scatterPoints.length < 2) return false;
    const xs = scatterPoints.map(p => p.x);
    const minX = Math.min(...xs);
    const maxX = Math.max(...xs);
    return minX > 0 && maxX / minX >= 20;
  }, [scatterPoints]);
  const namespaceNodes: HierarchyNode[] = useMemo(() => {
    if (!rows.length) return [];
    const grouped = new Map<string, ServiceSummary[]>();
    for (const s of rows) {
      const ns = s.namespace || t('common.all');
      const list = grouped.get(ns);
      if (list) list.push(s);
      else grouped.set(ns, [s]);
    }
    return [...grouped.entries()].map(([ns, list]) => {
      const hasDown = list.some(s => s.status === 'down');
      const hasDegraded = list.some(s => s.status === 'degraded');
      const hasOk = list.some(s => s.status === 'ok');
      const tone: Tone = hasDown ? 'bad' : hasDegraded ? 'warn' : hasOk ? 'ok' : 'neutral';
      return {
        key: `ns:${ns}`,
        name: ns,
        tone,
        children: list.map(s => ({
          key: identityKey(s),
          name: s.name,
          value: 1,
          tone: statusTones[s.status],
          detail: [
            t(`services.status.${serviceStatusKey(s)}`),
            s.error_rate != null ? formatPercent(s.error_rate) : null,
            s.p99_seconds != null ? `P99 ${formatDuration(s.p99_seconds * 1000)}` : null,
          ].filter(Boolean).join(' · '),
        })),
      };
    });
  }, [rows, t]);
  const statusChips = data ? (
    <ToggleChips
      aria-label={t('services.statusFilter')}
      value={statuses.length === 0 ? ['all'] : statuses}
      onChange={next => setStatuses(next.includes('all') && statuses.length > 0 ? [] : next.filter((value): value is ServiceStatusKey => value !== 'all'))}
      options={[
        { value: 'all' as const, label: <ChipCount label={t('common.all')} count={data.stats.count} /> },
        ...serviceStatusKeys
          .filter(status => count(status) > 0 || statuses.includes(status))
          .map(status => ({ value: status, label: <ChipCount label={t(`services.status.${status}`)} count={count(status)} dot={statusDot[status]} /> })),
      ]}
    />
  ) : null;
  const namespaceFilter = namespaceOptions ? (
    <FilterSelect
      label={t('services.namespaceFilter')}
      value={namespace}
      onChange={value => update({ namespace: value })}
      options={namespaceOptions}
      className="min-w-0 sm:max-w-64"
    />
  ) : null;
  const activeFilterCount = (statuses.length > 0 ? 1 : 0) + (namespace ? 1 : 0);

  return (
    <PinnedPage
      scrollKey={scrollKey}
      header={
        <>
        <PageHeader
          title={data ? (
            <span className="inline-flex items-center gap-1.5">
              <span>{t('services.title')}</span>
              <InfoTip>{t('services.hint', { minutes: data.window_seconds / 60 })}</InfoTip>
            </span>
          ) : t('services.title')}
          actions={
            <>
              <TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} />
              <ServiceDirectory initial={search} />
              <ServiceDrawerButton range={shownRange} rows={rows} />
              {data?.requests_query && <GrafanaExploreLink config={config} source="prometheus" query={data.requests_query} range={shownRange} />}
              {snapshot || fixed ? (
                <Button onClick={resume} title={t('services.resume')}>
                  <Play size={14} aria-hidden />
                  {t('services.resume')}
                </Button>
              ) : (
                <>
                  {data && data.service_count > data.page_size && (
                    <Button onClick={freeze} disabled={services.isFetching} title={t('services.freezeHint')}>
                      <Pause size={14} aria-hidden />{t('services.freeze')}
                    </Button>
                  )}
                  <Button onClick={manualRefresh}>
                    <RefreshCw size={14} aria-hidden className={services.isFetching ? 'animate-spin' : ''} />
                    {t('common.refresh')}
                  </Button>
                </>
              )}
            </>
          }
        />
          {(ready || services.isPending) && (
            <>
                <div className="flex flex-wrap items-center gap-2">
                  <SearchBox
                    label={t('services.search.label')}
                    placeholder={t('services.search.placeholder')}
                    value={search}
                    onChange={q => update({ q })}
                    className="min-w-0 flex-[1_1_186px] max-w-80"
                  />
                  {ready && data ? (
                    <>
                      <div className="sm:hidden">
                        <Popover>
                          <PopoverTrigger asChild>
                            <Button variant="secondary" size="sm" className="gap-1.5">
                              <SlidersHorizontal size={13} aria-hidden />
                              <span>{t('services.filterButton')}</span>
                              {activeFilterCount > 0 && <span aria-hidden className="size-1.5 rounded-full bg-accent-fg" />}
                            </Button>
                          </PopoverTrigger>
                          <PopoverContent align="end" className="flex w-[min(22rem,calc(100vw-2rem))] flex-col gap-3 p-3">
                            {statusChips}
                            {namespaceFilter}
                            <div className="border-t border-line pt-2">
                              <ServiceDrawerButton instrumentation />
                            </div>
                          </PopoverContent>
                        </Popover>
                      </div>
                      <div className="hidden sm:contents">
                        {statusChips}
                        {namespaceFilter}
                      </div>
                      {snapshot && !services.isError && (
                        <span role="status" className="inline-flex items-center gap-1.5 text-xs tabular-nums text-muted">
                          <Pause size={12} aria-hidden />
                          {snapshot === 'create' ? t('services.freezing') : t('services.frozen', { time: formatTime(range.end * 1000, timeZone) })}
                        </span>
                      )}
                      <span className="ml-auto hidden sm:inline-flex"><ServiceDrawerButton instrumentation /></span>
                    </>
                  ) : (
                    <div aria-hidden className="hidden items-center gap-2 sm:flex">
                      <span className="ui-skeleton h-7 w-20 rounded-full" />
                      <span className="ui-skeleton h-7 w-24 rounded-full" />
                      <span className="ui-skeleton h-7 w-28 rounded-md" />
                    </div>
                  )}
                </div>
            </>
          )}
        </>
      }
    >
      {expired ? (
        <Panel><EmptyState title={t('services.expired')} action={<Button onClick={resume}>{t('services.resume')}</Button>} /></Panel>
      ) : services.isError && !data ? (
        <Panel>
          <SourceErrorState error={services.error} onRetry={manualRefresh} />
        </Panel>
      ) : services.isPending || !data ? (
        <div role="status" aria-label={t('common.loading')} className="flex flex-col gap-3">
          <div className="grid gap-3 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
            <span className="ui-skeleton h-[116px] rounded-[var(--radius-panel)]" />
            <span className="ui-skeleton h-[116px] rounded-[var(--radius-panel)]" />
          </div>
          <Panel className="px-4 py-3">
            <Skeleton height={230} />
          </Panel>
          <Panel className="p-4">
            <div className="flex flex-col gap-2.5">
              {Array.from({ length: 8 }, (_, idx) => (
                <span key={idx} className="ui-skeleton h-10 w-full rounded-md" />
              ))}
            </div>
          </Panel>
        </div>
      ) : (
        <>
          {services.isError && <StaleStrip onRetry={manualRefresh} />}

          {ready && <div className={`grid gap-3 ${groups > 1 ? 'items-start' : ''} ${summaryColumns}`}>
            <ServiceStats data={data} onPickStatus={toggleStatus} />
            {showComponents && (
              <ServiceComponents items={data.components} counts={data.component_counts} search={settled} onlyAbnormal={onlyAbnormal} />
            )}
          </div>}

          {ready && (scatterPoints.length > 0 || namespaceNodes.length > 0) && (
            <Panel className="px-4 py-3">
              <InteractiveChartFrame
                collapsible
                defaultCollapsed={scatterPoints.length < 3 && (chartView === 'scatter' || namespaceNodes.length === 0)}
                showTableToggle={false}
                title={chartView === 'scatter' && scatterPoints.length > 0 ? t('services.stats.scatterTitle') : t('services.stats.namespaceHealth')}
                extra={scatterPoints.length > 0 && namespaceNodes.length > 0 ? (
                  <Segmented<'scatter' | 'treemap'>
                    size="xs"
                    label={t('services.stats.scatterTitle')}
                    value={chartView}
                    onChange={setChartView}
                    options={[
                      { value: 'scatter', label: t('services.stats.scatterTitle') },
                      { value: 'treemap', label: t('services.stats.namespaceHealth') },
                    ]}
                  />
                ) : undefined}
              >
                {chartView === 'treemap' || scatterPoints.length === 0 ? (
                  <HierarchyTreemapChart
                    sourceKey="services-page-namespace-health"
                    ariaLabel={t('services.stats.namespaceHealth')}
                    nodes={namespaceNodes}
                    height={230}
                    onNodeClick={key => {
                      if (key.startsWith('ns:')) {
                        const ns = key.slice(3);
                        update({ namespace: ns === t('common.all') ? '' : ns });
                        return;
                      }
                      const target = rows.find(item => identityKey(item) === key);
                      if (!target) return;
                      if (target.node_id) {
                        const ctx = serviceContext(new URLSearchParams(params));
                        void navigate(`/services/${target.node_id}${ctx.toString() ? `?${ctx}` : ''}`);
                      } else {
                        update({ q: target.name });
                      }
                    }}
                  />
                ) : (
                  <QuadrantScatterChart
                    sourceKey="services-page-scatter"
                    ariaLabel={t('services.stats.scatterTitle')}
                    points={scatterPoints}
                    xName={t('services.stats.scatterP99')}
                    yName={t('services.stats.scatterError')}
                    xThreshold={500}
                    yThreshold={1}
                    xThresholdLabel="500ms"
                    yThresholdLabel="1%"
                    quadrantLabels={{
                      topLeft: t('services.stats.quadrant.topLeft'),
                      topRight: t('services.stats.quadrant.topRight'),
                      bottomLeft: t('services.stats.quadrant.bottomLeft'),
                      bottomRight: t('services.stats.quadrant.bottomRight'),
                    }}
                    quadrantTones={{
                      topLeft: 'warn',
                      topRight: 'bad',
                      bottomLeft: 'ok',
                      bottomRight: 'warn',
                    }}
                    xLog={scatterLogX}
                    height={230}
                    onPointClick={key => {
                      const target = rows.find(item => identityKey(item) === key);
                      if (!target) return;
                      if (target.node_id) {
                        const ctx = serviceContext(new URLSearchParams(params));
                        void navigate(`/services/${target.node_id}${ctx.toString() ? `?${ctx}` : ''}`);
                      } else {
                        update({ q: target.name });
                      }
                    }}
                  />
                )}
              </InteractiveChartFrame>
            </Panel>
          )}

          {data.warnings.length > 0 && (
            <div role="status" className="rounded-lg border border-line px-3 py-2 text-xs leading-5 text-warn [overflow-wrap:anywhere]">
              {data.warnings.map(warning => (
                <p key={warning.code}>{t(`services.warnings.${warning.code}`, { ...warningValues(warning.params), defaultValue: warning.code })}</p>
              ))}
              <div className="mt-1 flex flex-wrap gap-x-4 text-accent-fg">
                {data.requests_query && <Link state={jump} to={metricsHref(data.requests_query, shownSeconds, frozen ? { from: shownStart, to: shownEnd } : undefined)}>{t('services.check.metrics')}</Link>}
                <button type="button" onClick={manualRefresh}>{t('common.retry')}</button>
              </div>
            </div>
          )}

          {data.service_count === 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel px-4 py-2.5 text-[13px] text-muted">
              <span>{t(data.warnings.some(warning => warning.code === 'trace_probe_unavailable') ? 'services.unverified' : data.components.length ? 'services.noTraced' : 'services.empty')}</span>
              {!ready && <ServiceDrawerButton instrumentation />}
              {!data.warnings.length && <Button size="sm" variant="ghost" onClick={manualRefresh}>{t('common.refresh')}</Button>}
            </div>
          ) : data.total === 0 ? (
            <Panel>
              <EmptyState title={t('services.noMatch')} action={<Button size="sm" onClick={clearFilters}>{t('services.clearFilters')}</Button>} />
            </Panel>
          ) : (
          <Panel className="@container" footer={data.total > data.page_size && (
            <Pagination jump page={data.page} pageSize={data.page_size} total={data.total} onPage={n => update({ page: String(n) })} />
          )}>
            <Table density="compact" busy={services.isPlaceholderData} aria-label={t('services.table.label')} className="w-full table-fixed tabular-nums [overflow-wrap:anywhere] [&_th]:whitespace-nowrap">
              <THead className="sticky top-0 z-[1] bg-panel">
                <Tr>
                  {sortHeader('name', t('services.table.service'), 'text-left')}
                  {sortHeader('status', t('services.table.status'), 'w-[42%] text-center @[380px]:w-36 @[800px]:w-40')}
                  {sortHeader('rps', t('services.table.requests'), 'hidden w-28 text-right @[640px]:table-cell')}
                  {sortHeader('error_rate', t('services.table.errorRate'), 'hidden w-24 text-right @[640px]:table-cell')}
                  {sortHeader('p99_seconds', t('services.table.p99'), 'hidden w-28 text-right @[640px]:table-cell')}
                  <Th className="hidden w-40 pl-4 text-center @[1000px]:table-cell">{t('services.table.trend')}</Th>
                  {sortHeader('instances', t('services.table.instances'), 'hidden w-24 text-right @[800px]:table-cell')}
                  <Th className="hidden w-[15%] text-left @[1000px]:table-cell">{t('services.table.dependencies')}</Th>
                </Tr>
              </THead>
              <TBody inert={services.isPlaceholderData && (data.page !== filters.page || settled !== filters.q)}>
                <ServiceGrafana.Provider value={config}>
                  <ServiceRows rows={rows} nodesResolved={!!data.nodes_resolved} range={shownRange} frozen={frozen} trendWindow={trendWindow} metrics={traceMetrics} timeZone={timeZone}
                    origin={origin} placeholder={services.isPlaceholderData} />
                </ServiceGrafana.Provider>
              </TBody>
            </Table>
          </Panel>
          )}

        </>
      )}
    </PinnedPage>
  );
}
